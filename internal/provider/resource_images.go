package provider

import (
	"context"
	"os"
	"path/filepath"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringdefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/lilincmu/terraform-provider-yoto/internal/yoto"
)

// ---------------------------------------------------------------- cover image

var (
	_ resource.ResourceWithConfigure  = (*coverImageResource)(nil)
	_ resource.ResourceWithModifyPlan = (*coverImageResource)(nil)
)

// NewCoverImageResource returns the yoto_cover_image resource.
func NewCoverImageResource() resource.Resource { return &coverImageResource{} }

type coverImageResource struct{ client *yoto.Client }

type coverImageModel struct {
	ID          types.String `tfsdk:"id"`
	File        types.String `tfsdk:"file"`
	SourceHash  types.String `tfsdk:"source_hash"`
	ContentType types.String `tfsdk:"content_type"`
	CoverType   types.String `tfsdk:"cover_type"`
	MediaID     types.String `tfsdk:"media_id"`
	MediaURL    types.String `tfsdk:"media_url"`
}

func (r *coverImageResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_cover_image"
}

func fileAttrs(kind string) map[string]schema.Attribute {
	return map[string]schema.Attribute{
		"file": schema.StringAttribute{
			Required:            true,
			MarkdownDescription: "Path to a local " + kind + " file. Changing only the path does not re-upload.",
		},
		"source_hash": schema.StringAttribute{
			Optional: true, Computed: true,
			MarkdownDescription: "Hash of the source file; computed from the file (`sha256:<hex>`) when unset. Changing it re-uploads.",
			PlanModifiers:       []planmodifier.String{stringplanmodifier.RequiresReplaceIfConfigured()},
		},
		"content_type": schema.StringAttribute{
			Optional: true, MarkdownDescription: "MIME type of the upload. Guessed from the file extension when unset.",
			PlanModifiers: []planmodifier.String{stringplanmodifier.RequiresReplace()},
		},
	}
}

func (r *coverImageResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	keep := []planmodifier.String{stringplanmodifier.UseStateForUnknown()}
	attrs := fileAttrs("image (png, jpg)")
	attrs["id"] = schema.StringAttribute{Computed: true, MarkdownDescription: "Same as `media_id`.", PlanModifiers: keep}
	attrs["cover_type"] = schema.StringAttribute{
		Optional: true, Computed: true, Default: stringdefault.StaticString("default"),
		MarkdownDescription: "Yoto cover type that sets the resize target: `default` (638x1011), `myo`, `stories`, `music`, `podcast`, `radio`, `sfx`, `activities`.",
		Validators:          []validator.String{stringvalidator.OneOf("default", "activities", "music", "myo", "podcast", "radio", "sfx", "stories")},
		PlanModifiers:       []planmodifier.String{stringplanmodifier.RequiresReplace()},
	}
	attrs["media_id"] = schema.StringAttribute{Computed: true, PlanModifiers: keep, MarkdownDescription: "Yoto media id."}
	attrs["media_url"] = schema.StringAttribute{Computed: true, PlanModifiers: keep, MarkdownDescription: "Cover URL; pass to `yoto_card.cover_url`."}
	resp.Schema = schema.Schema{
		MarkdownDescription: "Uploads a card cover image (auto-converted by Yoto). Destroying only removes it from state.",
		Attributes:          attrs,
	}
}

func (r *coverImageResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.client = configureClient(req.ProviderData, &resp.Diagnostics)
}

func (r *coverImageResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	planSourceHash(ctx, req, resp)
}

func readUpload(p string, ct types.String, sourceHash *types.String) ([]byte, string, error) {
	b, err := os.ReadFile(p)
	if err != nil {
		return nil, "", err
	}
	if sourceHash.IsUnknown() {
		sum, err := fileSHA256(p)
		if err != nil {
			return nil, "", err
		}
		*sourceHash = types.StringValue("sha256:" + sum)
	}
	t := ct.ValueString()
	if t == "" {
		t = contentTypeFor(p)
	}
	return b, t, nil
}

func (r *coverImageResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var m coverImageModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	data, ct, err := readUpload(m.File.ValueString(), m.ContentType, &m.SourceHash)
	if err != nil {
		resp.Diagnostics.AddAttributeError(path.Root("file"), "Cannot read image", err.Error())
		return
	}
	ci, err := r.client.UploadCoverImage(ctx, data, ct, m.CoverType.ValueString())
	if err != nil {
		resp.Diagnostics.AddError("Cover upload failed", err.Error())
		return
	}
	m.MediaID = types.StringValue(ci.MediaID)
	m.MediaURL = types.StringValue(ci.MediaURL)
	m.ID = m.MediaID
	if ci.MediaID == "" {
		m.ID = m.MediaURL
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &m)...)
}

func (r *coverImageResource) Read(context.Context, resource.ReadRequest, *resource.ReadResponse) {}

func (r *coverImageResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	copyPlanToState(ctx, req.Plan, &resp.State, &resp.Diagnostics)
}

func (r *coverImageResource) Delete(_ context.Context, _ resource.DeleteRequest, resp *resource.DeleteResponse) {
	stateOnlyDeleteWarning(&resp.Diagnostics, "cover image")
}

// ----------------------------------------------------------------------- icon

var (
	_ resource.ResourceWithConfigure  = (*iconResource)(nil)
	_ resource.ResourceWithModifyPlan = (*iconResource)(nil)
)

// NewIconResource returns the yoto_icon resource.
func NewIconResource() resource.Resource { return &iconResource{} }

type iconResource struct{ client *yoto.Client }

type iconModel struct {
	ID          types.String `tfsdk:"id"`
	File        types.String `tfsdk:"file"`
	SourceHash  types.String `tfsdk:"source_hash"`
	ContentType types.String `tfsdk:"content_type"`
	MediaID     types.String `tfsdk:"media_id"`
	Icon        types.String `tfsdk:"icon"`
	URL         types.String `tfsdk:"url"`
}

func (r *iconResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_icon"
}

func (r *iconResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	keep := []planmodifier.String{stringplanmodifier.UseStateForUnknown()}
	attrs := fileAttrs("image (ideally a 16x16 png)")
	attrs["id"] = schema.StringAttribute{Computed: true, MarkdownDescription: "Same as `media_id`.", PlanModifiers: keep}
	attrs["media_id"] = schema.StringAttribute{Computed: true, PlanModifiers: keep, MarkdownDescription: "Yoto media id of the icon."}
	attrs["icon"] = schema.StringAttribute{Computed: true, PlanModifiers: keep, MarkdownDescription: "Icon reference `yoto:#<media_id>`; pass to a chapter's or track's `icon`."}
	attrs["url"] = schema.StringAttribute{Computed: true, PlanModifiers: keep, MarkdownDescription: "Icon image URL, when Yoto returns one."}
	resp.Schema = schema.Schema{
		MarkdownDescription: "Uploads a 16x16 display icon (Yoto auto-converts other sizes). Destroying only removes it from state.",
		Attributes:          attrs,
	}
}

func (r *iconResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.client = configureClient(req.ProviderData, &resp.Diagnostics)
}

func (r *iconResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	planSourceHash(ctx, req, resp)
}

func (r *iconResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var m iconModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	p := m.File.ValueString()
	data, ct, err := readUpload(p, m.ContentType, &m.SourceHash)
	if err != nil {
		resp.Diagnostics.AddAttributeError(path.Root("file"), "Cannot read icon", err.Error())
		return
	}
	name := strings.TrimSuffix(filepath.Base(p), filepath.Ext(p))
	di, err := r.client.UploadDisplayIcon(ctx, data, ct, name)
	if err != nil {
		resp.Diagnostics.AddError("Icon upload failed", err.Error())
		return
	}
	m.MediaID = types.StringValue(di.MediaID)
	m.ID = m.MediaID
	m.Icon = types.StringValue("yoto:#" + di.MediaID)
	m.URL = types.StringValue(di.URLString())
	resp.Diagnostics.Append(resp.State.Set(ctx, &m)...)
}

func (r *iconResource) Read(context.Context, resource.ReadRequest, *resource.ReadResponse) {}

func (r *iconResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	copyPlanToState(ctx, req.Plan, &resp.State, &resp.Diagnostics)
}

func (r *iconResource) Delete(_ context.Context, _ resource.DeleteRequest, resp *resource.DeleteResponse) {
	stateOnlyDeleteWarning(&resp.Diagnostics, "icon")
}
