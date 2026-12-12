package provider

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/hashicorp/terraform-plugin-framework-timeouts/resource/timeouts"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/booldefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/boolplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/float64planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/int64planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/lilincmu/terraform-provider-yoto/internal/yoto"
)

var (
	_ resource.Resource               = (*audioResource)(nil)
	_ resource.ResourceWithConfigure  = (*audioResource)(nil)
	_ resource.ResourceWithModifyPlan = (*audioResource)(nil)
)

// NewAudioResource returns the yoto_audio resource.
func NewAudioResource() resource.Resource { return &audioResource{} }

type audioResource struct {
	client *yoto.Client
	// pollInitial overrides the first poll delay (tests).
	pollInitial time.Duration
}

type audioModel struct {
	ID          types.String   `tfsdk:"id"`
	File        types.String   `tfsdk:"file"`
	SourceHash  types.String   `tfsdk:"source_hash"`
	ContentType types.String   `tfsdk:"content_type"`
	Loudnorm    types.Bool     `tfsdk:"loudnorm"`
	TrackURL    types.String   `tfsdk:"track_url"`
	SHA256      types.String   `tfsdk:"sha256"`
	Duration    types.Float64  `tfsdk:"duration"`
	FileSize    types.Int64    `tfsdk:"file_size"`
	Format      types.String   `tfsdk:"format"`
	Channels    types.String   `tfsdk:"channels"`
	Timeouts    timeouts.Value `tfsdk:"timeouts"`
}

func (r *audioResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_audio"
}

func (r *audioResource) Schema(ctx context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	keep := []planmodifier.String{stringplanmodifier.UseStateForUnknown()}
	resp.Schema = schema.Schema{
		MarkdownDescription: "Uploads an audio file to Yoto and waits for it to be transcoded. " +
			"Pass the whole resource to a track's `audio` attribute in `yoto_card`.\n\n" +
			"Changing the file contents (or `source_hash`) uploads it again. Destroying this resource only removes it " +
			"from state: Yoto has no API to delete uploaded media.\n\n" +
			"Creating waits for the transcode for up to `timeouts.create` (default 30m). Right after an upload Yoto may " +
			"not know it yet; that is retried for up to 10 minutes before the upload is reported as possibly rejected.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				Computed: true, MarkdownDescription: "Same as `sha256`.", PlanModifiers: keep,
			},
			"file": schema.StringAttribute{
				Required:            true,
				MarkdownDescription: "Path to a local audio file (mp3, m4a, wav, flac, ogg ...). Changing only the path does not re-upload.",
			},
			"source_hash": schema.StringAttribute{
				Optional: true, Computed: true,
				MarkdownDescription: "Hash of the source file. Computed from the file (`sha256:<hex>`) when unset; " +
					"set it yourself (e.g. `filesha256(...)`) to avoid hashing large files at plan time. Changing it re-uploads.",
				PlanModifiers: []planmodifier.String{stringplanmodifier.RequiresReplaceIfConfigured()},
			},
			"content_type": schema.StringAttribute{
				Optional: true, MarkdownDescription: "MIME type sent with the upload. Guessed from the file extension when unset.",
			},
			"loudnorm": schema.BoolAttribute{
				Optional: true, Computed: true, Default: booldefault.StaticBool(false),
				MarkdownDescription: "Ask Yoto to loudness-normalise while transcoding. Default `false`.",
				PlanModifiers:       []planmodifier.Bool{boolplanmodifier.RequiresReplace()},
			},
			"track_url": schema.StringAttribute{
				Computed: true, MarkdownDescription: "Track reference to use on a card, `yoto:#<sha256>`.", PlanModifiers: keep,
			},
			"sha256": schema.StringAttribute{
				Computed: true, MarkdownDescription: "Yoto's SHA-256 of the transcoded audio (base64url, 43 characters).", PlanModifiers: keep,
			},
			"duration": schema.Float64Attribute{
				Computed: true, MarkdownDescription: "Duration in seconds.",
				PlanModifiers: []planmodifier.Float64{float64planmodifier.UseStateForUnknown()},
			},
			"file_size": schema.Int64Attribute{
				Computed: true, MarkdownDescription: "Transcoded file size in bytes.",
				PlanModifiers: []planmodifier.Int64{int64planmodifier.UseStateForUnknown()},
			},
			"format": schema.StringAttribute{
				Computed: true, MarkdownDescription: "Transcoded format, e.g. `opus` or `aac`.", PlanModifiers: keep,
			},
			"channels": schema.StringAttribute{
				Computed: true, MarkdownDescription: "`mono` or `stereo`.", PlanModifiers: keep,
			},
			"timeouts": timeouts.Attributes(ctx, timeouts.Opts{Create: true}),
		},
	}
}

func (r *audioResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.client = configureClient(req.ProviderData, &resp.Diagnostics)
}

func (r *audioResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	planSourceHash(ctx, req, resp)
}

func (r *audioResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var m audioModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	timeout, d := m.Timeouts.Create(ctx, 30*time.Minute)
	resp.Diagnostics.Append(d...)
	if resp.Diagnostics.HasError() {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	p := m.File.ValueString()
	f, err := os.Open(p)
	if err != nil {
		resp.Diagnostics.AddAttributeError(path.Root("file"), "Cannot open audio file", err.Error())
		return
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		resp.Diagnostics.AddError("Cannot stat audio file", err.Error())
		return
	}
	ct := m.ContentType.ValueString()
	if ct == "" {
		ct = contentTypeFor(p)
	}

	// Passing the source sha256 lets Yoto recognise a file it already has:
	// it then returns no upload URL and the PUT is skipped (verified live).
	srcSum, err := fileSHA256(p)
	if err != nil {
		resp.Diagnostics.AddError("Cannot hash audio file", err.Error())
		return
	}
	up, err := r.client.GetAudioUploadURL(ctx, srcSum, filepath.Base(p))
	if err != nil {
		resp.Diagnostics.AddError("Cannot get upload URL", err.Error())
		return
	}
	if up.UploadURL != "" {
		if err := r.client.PutUpload(ctx, up.UploadURL, f, st.Size(), ct); err != nil {
			resp.Diagnostics.AddError("Audio upload failed", err.Error())
			return
		}
	}
	t, err := r.client.WaitForTranscode(ctx, up.UploadID, m.Loudnorm.ValueBool(), yoto.PollOptions{Initial: r.pollInitial})
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) {
			resp.Diagnostics.AddError("Audio transcode did not finish",
				fmt.Sprintf("%v\n\nLong files can take a while; raise `timeouts.create` (currently %s) and apply again.", err, timeout))
		} else {
			resp.Diagnostics.AddError("Audio transcode failed", err.Error())
		}
		return
	}
	info := t.TranscodedInfo
	m.SHA256 = types.StringValue(t.TranscodedSha256)
	m.ID = m.SHA256
	m.TrackURL = types.StringValue("yoto:#" + t.TranscodedSha256)
	m.Duration = types.Float64Value(info.Duration)
	m.FileSize = types.Int64Value(int64(info.FileSize))
	m.Format = types.StringValue(info.Format)
	m.Channels = types.StringValue(info.ChannelsString())
	if m.SourceHash.IsUnknown() {
		m.SourceHash = types.StringValue("sha256:" + srcSum)
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &m)...)
}

// Read keeps state as is: uploaded media cannot be looked up by hash.
func (r *audioResource) Read(context.Context, resource.ReadRequest, *resource.ReadResponse) {}

func (r *audioResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	copyPlanToState(ctx, req.Plan, &resp.State, &resp.Diagnostics)
}

func (r *audioResource) Delete(_ context.Context, _ resource.DeleteRequest, resp *resource.DeleteResponse) {
	stateOnlyDeleteWarning(&resp.Diagnostics, "audio upload")
}
