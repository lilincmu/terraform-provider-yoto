package provider

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework-validators/int64validator"
	"github.com/hashicorp/terraform-plugin-framework-validators/listvalidator"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/booldefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/int64planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/objectplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-framework/types/basetypes"

	"github.com/lilincmu/terraform-provider-yoto/internal/yoto"
)

var (
	_ resource.ResourceWithConfigure      = (*cardResource)(nil)
	_ resource.ResourceWithImportState    = (*cardResource)(nil)
	_ resource.ResourceWithValidateConfig = (*cardResource)(nil)
	_ resource.ResourceWithModifyPlan     = (*cardResource)(nil)
)

// NewCardResource returns the yoto_card resource.
func NewCardResource() resource.Resource { return &cardResource{} }

type cardResource struct{ client *yoto.Client }

type cardModel struct {
	ID            types.String  `tfsdk:"id"`
	CardID        types.String  `tfsdk:"card_id"`
	Title         types.String  `tfsdk:"title"`
	Description   types.String  `tfsdk:"description"`
	CoverURL      types.String  `tfsdk:"cover_url"`
	Config        types.Object  `tfsdk:"config"`
	Chapters      types.List    `tfsdk:"chapters"`
	AllowDelete   types.Bool    `tfsdk:"allow_delete"`
	TotalDuration types.Float64 `tfsdk:"total_duration"`
	TotalFileSize types.Int64   `tfsdk:"total_file_size"`
}

type configModel struct {
	Autoadvance   types.String `tfsdk:"autoadvance"`
	ResumeTimeout types.Int64  `tfsdk:"resume_timeout"`
	Shuffle       types.List   `tfsdk:"shuffle"`
}

type shuffleModel struct {
	Start types.Int64 `tfsdk:"start"`
	End   types.Int64 `tfsdk:"end"`
	Limit types.Int64 `tfsdk:"limit"`
}

type chapterModel struct {
	Title  types.String `tfsdk:"title"`
	Icon   types.String `tfsdk:"icon"`
	Tracks types.List   `tfsdk:"tracks"`
}

type trackModel struct {
	Title     types.String `tfsdk:"title"`
	Icon      types.String `tfsdk:"icon"`
	Audio     types.Object `tfsdk:"audio"`
	StreamURL types.String `tfsdk:"stream_url"`
	Format    types.String `tfsdk:"format"`
}

type audioRefModel struct {
	TrackURL types.String  `tfsdk:"track_url"`
	Duration types.Float64 `tfsdk:"duration"`
	FileSize types.Int64   `tfsdk:"file_size"`
	Format   types.String  `tfsdk:"format"`
	Channels types.String  `tfsdk:"channels"`
}

var (
	audioRefTypes = map[string]attr.Type{
		"track_url": types.StringType, "duration": types.Float64Type, "file_size": types.Int64Type,
		"format": types.StringType, "channels": types.StringType,
	}
	trackTypes = map[string]attr.Type{
		"title": types.StringType, "icon": types.StringType, "audio": types.ObjectType{AttrTypes: audioRefTypes},
		"stream_url": types.StringType, "format": types.StringType,
	}
	chapterTypes = map[string]attr.Type{
		"title": types.StringType, "icon": types.StringType, "tracks": types.ListType{ElemType: types.ObjectType{AttrTypes: trackTypes}},
	}
	shuffleTypes = map[string]attr.Type{"start": types.Int64Type, "end": types.Int64Type, "limit": types.Int64Type}
	configTypes  = map[string]attr.Type{
		"autoadvance": types.StringType, "resume_timeout": types.Int64Type,
		"shuffle": types.ListType{ElemType: types.ObjectType{AttrTypes: shuffleTypes}},
	}
)

var iconRef = regexp.MustCompile(`^yoto:#[A-Za-z0-9_-]+$`)

func iconAttr(what string) schema.StringAttribute {
	return schema.StringAttribute{
		Optional: true,
		MarkdownDescription: "16x16 display icon for the " + what + ", as `yoto:#<mediaId>` " +
			"(from `yoto_icon.icon` or `data.yoto_public_icons`).",
		Validators: []validator.String{stringvalidator.RegexMatches(iconRef, "must look like yoto:#<mediaId>")},
	}
}

func (r *cardResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_card"
}

func (r *cardResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	keepStr := []planmodifier.String{stringplanmodifier.UseStateForUnknown()}
	resp.Schema = schema.Schema{
		MarkdownDescription: "A Yoto *Make Your Own* playlist (what a physical MYO card plays).\n\n" +
			"The card is **never replaced**: physical cards are linked to a playlist in the Yoto app and that link " +
			"cannot be recreated through the API. Updates read the current card, change only the fields managed here " +
			"and post it back, so settings made in the app (edit settings, sharing, category, ...) are preserved.\n\n" +
			"Chapters are matched to the existing card by what they play: the same tracks, else the same first track, " +
			"else the same title (each only when no other chapter shares it), else the same position. Fields the provider doesn't manage (ambient, `availableFrom`, " +
			"app-assigned keys and labels, ...) stay with the matched chapter, so reordering, inserting or removing " +
			"chapters keeps each chapter's app settings. A track keeps its own such fields as long as the chapter still " +
			"plays the same audio. Chapters and tracks get positional keys (`01`, `02`, ...), so inserting or moving a " +
			"chapter renumbers the chapters after it and resets the player's resume position for them.\n\n" +
			"An update is refused if the card was deleted or edited in the Yoto app after Terraform last read it, " +
			"so app changes are never silently overwritten. Run `terraform apply` again to pick them up.\n\n" +
			"Destroying the resource deletes the playlist only when `allow_delete = true`; otherwise it is just removed " +
			"from state.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{Computed: true, PlanModifiers: keepStr, MarkdownDescription: "Same as `card_id`."},
			"card_id": schema.StringAttribute{
				Computed: true, PlanModifiers: keepStr,
				MarkdownDescription: "Yoto card id (5 characters). Import with `terraform import yoto_card.x <card_id>`.",
			},
			"title": schema.StringAttribute{
				Required: true, MarkdownDescription: "Playlist title (1-140 characters).",
				Validators: []validator.String{stringvalidator.LengthBetween(1, 140)},
			},
			"description": schema.StringAttribute{
				Optional: true, Computed: true, PlanModifiers: keepStr,
				MarkdownDescription: "Playlist description. Left as is when unset; set `\"\"` to clear.",
			},
			"cover_url": schema.StringAttribute{
				Optional: true, Computed: true, PlanModifiers: keepStr,
				MarkdownDescription: "Cover image URL, usually `yoto_cover_image.x.media_url`. Left as is when unset; set `\"\"` to remove.",
			},
			"config": schema.SingleNestedAttribute{
				Optional: true, Computed: true,
				PlanModifiers:       []planmodifier.Object{objectplanmodifier.UseStateForUnknown()},
				MarkdownDescription: "Playback settings. Attributes left unset keep their current value.",
				Attributes: map[string]schema.Attribute{
					"autoadvance": schema.StringAttribute{
						Optional: true, Computed: true, PlanModifiers: keepStr,
						MarkdownDescription: "What happens at the end of a chapter: `next`, `repeat` or `none`.",
						Validators:          []validator.String{stringvalidator.OneOf("next", "repeat", "none")},
					},
					"resume_timeout": schema.Int64Attribute{
						Optional: true, Computed: true,
						PlanModifiers:       []planmodifier.Int64{int64planmodifier.UseStateForUnknown()},
						MarkdownDescription: "Seconds after which the player stops resuming where it left off (Yoto default 2592000 = 30 days).",
						Validators:          []validator.Int64{int64validator.AtLeast(0)},
					},
					"shuffle": schema.ListNestedAttribute{
						Optional: true,
						MarkdownDescription: "Shuffle ranges (players only, not the app). Each picks `limit` chapters at random " +
							"from 0-based chapter indexes `start`..`end` (inclusive). Omit for no shuffle.",
						Validators: []validator.List{listvalidator.SizeAtLeast(1)},
						NestedObject: schema.NestedAttributeObject{Attributes: map[string]schema.Attribute{
							"start": schema.Int64Attribute{Required: true, Validators: []validator.Int64{int64validator.AtLeast(0)}},
							"end":   schema.Int64Attribute{Required: true, Validators: []validator.Int64{int64validator.AtLeast(0)}},
							"limit": schema.Int64Attribute{Required: true, Validators: []validator.Int64{int64validator.AtLeast(1)}},
						}},
					},
				},
			},
			"chapters": schema.ListNestedAttribute{
				Required:            true,
				MarkdownDescription: "Chapters in play order. Each chapter has one or more tracks.",
				Validators:          []validator.List{listvalidator.SizeAtLeast(1)},
				NestedObject: schema.NestedAttributeObject{Attributes: map[string]schema.Attribute{
					"title": schema.StringAttribute{Required: true, Validators: []validator.String{stringvalidator.LengthAtLeast(1)}},
					"icon":  iconAttr("chapter (also used for its tracks unless they set their own)"),
					"tracks": schema.ListNestedAttribute{
						Required:   true,
						Validators: []validator.List{listvalidator.SizeAtLeast(1)},
						NestedObject: schema.NestedAttributeObject{Attributes: map[string]schema.Attribute{
							"title": schema.StringAttribute{Required: true, Validators: []validator.String{stringvalidator.LengthAtLeast(1)}},
							"icon":  iconAttr("track"),
							"audio": schema.SingleNestedAttribute{
								Optional: true,
								MarkdownDescription: "Uploaded audio. Pass a whole `yoto_audio` resource: `audio = yoto_audio.story`. " +
									"Exactly one of `audio` or `stream_url` is required.",
								Attributes: map[string]schema.Attribute{
									"track_url": schema.StringAttribute{Required: true},
									"duration":  schema.Float64Attribute{Required: true},
									"file_size": schema.Int64Attribute{Required: true},
									"format":    schema.StringAttribute{Required: true},
									"channels":  schema.StringAttribute{Optional: true},
								},
							},
							"stream_url": schema.StringAttribute{
								Optional:            true,
								MarkdownDescription: "HTTPS URL of a live stream or remote file (requires `format`).",
								Validators:          []validator.String{stringvalidator.RegexMatches(regexp.MustCompile(`^https://`), "must be an https:// URL")},
							},
							"format": schema.StringAttribute{
								Optional:            true,
								MarkdownDescription: "Audio format of `stream_url`, e.g. `mp3` or `aac`. Only for streams.",
							},
						}},
					},
				}},
			},
			"allow_delete": schema.BoolAttribute{
				Optional: true, Computed: true, Default: booldefault.StaticBool(false),
				MarkdownDescription: "Delete the playlist on Yoto when the resource is destroyed. Default `false`: " +
					"destroy only forgets it, so a physical card linked to it keeps working.",
			},
			"total_duration":  schema.Float64Attribute{Computed: true, MarkdownDescription: "Sum of track durations in seconds."},
			"total_file_size": schema.Int64Attribute{Computed: true, MarkdownDescription: "Sum of track sizes in bytes."},
		},
	}
}

func (r *cardResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.client = configureClient(req.ProviderData, &resp.Diagnostics)
}

// ValidateConfig enforces exactly one of audio / stream_url per track.
func (r *cardResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var chapters types.List
	resp.Diagnostics.Append(req.Config.GetAttribute(ctx, path.Root("chapters"), &chapters)...)
	if resp.Diagnostics.HasError() || chapters.IsNull() || chapters.IsUnknown() {
		return
	}
	var chs []chapterModel
	if d := chapters.ElementsAs(ctx, &chs, false); d.HasError() {
		return // contains unknowns; validated again at plan time
	}
	for i, ch := range chs {
		if ch.Tracks.IsNull() || ch.Tracks.IsUnknown() {
			continue
		}
		var trs []trackModel
		if d := ch.Tracks.ElementsAs(ctx, &trs, false); d.HasError() {
			continue
		}
		for j, t := range trs {
			p := path.Root("chapters").AtListIndex(i).AtName("tracks").AtListIndex(j)
			if t.Audio.IsUnknown() || t.StreamURL.IsUnknown() {
				continue
			}
			hasAudio, hasStream := !t.Audio.IsNull(), !t.StreamURL.IsNull()
			switch {
			case hasAudio == hasStream:
				resp.Diagnostics.AddAttributeError(p, "Invalid track", "Set exactly one of `audio` or `stream_url`.")
			case hasStream && t.Format.IsNull():
				resp.Diagnostics.AddAttributeError(p.AtName("format"), "Missing format", "`format` is required with `stream_url`.")
			case hasAudio && !t.Format.IsNull():
				resp.Diagnostics.AddAttributeError(p.AtName("format"), "Unexpected format", "`format` is only used with `stream_url`; audio tracks take it from `audio.format`.")
			}
		}
	}
}

// ModifyPlan computes the totals at plan time when every track is known.
func (r *cardResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	if req.Plan.Raw.IsNull() {
		return
	}
	var m cardModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	// Only the chapters matter; other unknowns (e.g. the totals themselves,
	// marked unknown by the framework) must not stop this.
	tv, err := m.Chapters.ToTerraformValue(ctx)
	if err != nil || !tv.IsFullyKnown() {
		return
	}
	spec, d := specFromPlan(ctx, m)
	if d.HasError() {
		return
	}
	dur, size := spec.totals()
	resp.Diagnostics.Append(resp.Plan.SetAttribute(ctx, path.Root("total_duration"), dur)...)
	resp.Diagnostics.Append(resp.Plan.SetAttribute(ctx, path.Root("total_file_size"), size)...)
}

// specFromPlan converts the planned model to a cardSpec.
func specFromPlan(ctx context.Context, m cardModel) (cardSpec, diag.Diagnostics) {
	var diags diag.Diagnostics
	s := cardSpec{Title: m.Title.ValueString()}
	if !m.Description.IsUnknown() && !m.Description.IsNull() {
		v := m.Description.ValueString()
		s.Description = &v
	}
	if !m.CoverURL.IsUnknown() && !m.CoverURL.IsNull() {
		v := m.CoverURL.ValueString()
		s.CoverURL = &v
	}
	if !m.Config.IsUnknown() && !m.Config.IsNull() {
		var c configModel
		diags.Append(m.Config.As(ctx, &c, basetypes.ObjectAsOptions{})...)
		cs := &configSpec{ShuffleSet: !c.Shuffle.IsUnknown()}
		if !c.Autoadvance.IsUnknown() && !c.Autoadvance.IsNull() {
			v := c.Autoadvance.ValueString()
			cs.Autoadvance = &v
		}
		if !c.ResumeTimeout.IsUnknown() && !c.ResumeTimeout.IsNull() {
			v := c.ResumeTimeout.ValueInt64()
			cs.ResumeTimeout = &v
		}
		if !c.Shuffle.IsNull() && !c.Shuffle.IsUnknown() {
			var sh []shuffleModel
			diags.Append(c.Shuffle.ElementsAs(ctx, &sh, false)...)
			for _, x := range sh {
				cs.Shuffle = append(cs.Shuffle, shuffleSpec{x.Start.ValueInt64(), x.End.ValueInt64(), x.Limit.ValueInt64()})
			}
		}
		s.Config = cs
	}
	var chs []chapterModel
	diags.Append(m.Chapters.ElementsAs(ctx, &chs, false)...)
	for _, ch := range chs {
		c := chapterSpec{Title: ch.Title.ValueString(), Icon: ch.Icon.ValueString()}
		var trs []trackModel
		diags.Append(ch.Tracks.ElementsAs(ctx, &trs, false)...)
		for _, t := range trs {
			ts := trackSpec{Title: t.Title.ValueString(), Icon: t.Icon.ValueString()}
			if !t.Audio.IsNull() {
				var a audioRefModel
				diags.Append(t.Audio.As(ctx, &a, basetypes.ObjectAsOptions{})...)
				ts.Type = "audio"
				ts.URL = a.TrackURL.ValueString()
				ts.Format = a.Format.ValueString()
				ts.Duration = a.Duration.ValueFloat64()
				ts.FileSize = a.FileSize.ValueInt64()
				ts.Channels = a.Channels.ValueString()
			} else {
				ts.Type = "stream"
				ts.URL = t.StreamURL.ValueString()
				ts.Format = t.Format.ValueString()
			}
			c.Tracks = append(c.Tracks, ts)
		}
		s.Chapters = append(s.Chapters, c)
	}
	return s, diags
}

// chaptersFromRemote builds the chapters value from the API, reusing prior
// state where it is semantically equal to avoid spurious diffs.
func chaptersFromRemote(ctx context.Context, rc remoteCard, prior types.List) (types.List, diag.Diagnostics) {
	var diags diag.Diagnostics
	var priorChs []chapterModel
	if !prior.IsNull() && !prior.IsUnknown() {
		diags.Append(prior.ElementsAs(ctx, &priorChs, false)...)
	}
	chVals := make([]attr.Value, 0, len(rc.Chapters))
	for i, ch := range rc.Chapters {
		var priorTrs []trackModel
		if i < len(priorChs) && !priorChs[i].Tracks.IsNull() && !priorChs[i].Tracks.IsUnknown() {
			diags.Append(priorChs[i].Tracks.ElementsAs(ctx, &priorTrs, false)...)
		}
		trVals := make([]attr.Value, 0, len(ch.Tracks))
		for j, t := range ch.Tracks {
			var pt *trackModel
			if j < len(priorTrs) {
				pt = &priorTrs[j]
			}
			tm := trackModel{
				Title: types.StringValue(t.Title), Icon: optString(t.Icon),
				Audio: types.ObjectNull(audioRefTypes), StreamURL: types.StringNull(), Format: types.StringNull(),
			}
			// Tracks inherit the chapter icon when they have none of their own.
			if t.Icon == ch.Icon && (pt == nil || pt.Icon.IsNull()) {
				tm.Icon = types.StringNull()
			}
			if t.Type == "stream" {
				tm.StreamURL = types.StringValue(t.URL)
				tm.Format = types.StringValue(t.Format)
			} else {
				var reuse bool
				if pt != nil && !pt.Audio.IsNull() && !pt.Audio.IsUnknown() {
					var a audioRefModel
					diags.Append(pt.Audio.As(ctx, &a, basetypes.ObjectAsOptions{})...)
					reuse = a.TrackURL.ValueString() == t.URL
				}
				if reuse {
					tm.Audio = pt.Audio
				} else {
					obj, d := types.ObjectValueFrom(ctx, audioRefTypes, audioRefModel{
						TrackURL: types.StringValue(t.URL), Duration: types.Float64Value(t.Duration),
						FileSize: types.Int64Value(t.FileSize), Format: types.StringValue(t.Format), Channels: optString(t.Channels),
					})
					diags.Append(d...)
					tm.Audio = obj
				}
			}
			obj, d := types.ObjectValueFrom(ctx, trackTypes, tm)
			diags.Append(d...)
			trVals = append(trVals, obj)
		}
		tracks, d := types.ListValue(types.ObjectType{AttrTypes: trackTypes}, trVals)
		diags.Append(d...)
		obj, d := types.ObjectValueFrom(ctx, chapterTypes, chapterModel{
			Title: types.StringValue(ch.Title), Icon: optString(ch.Icon), Tracks: tracks,
		})
		diags.Append(d...)
		chVals = append(chVals, obj)
	}
	l, d := types.ListValue(types.ObjectType{AttrTypes: chapterTypes}, chVals)
	diags.Append(d...)
	return l, diags
}

func optString(s string) types.String {
	if s == "" {
		return types.StringNull()
	}
	return types.StringValue(s)
}

// configFromRemote builds the config object from the API. Shuffle is kept
// null when absent so it matches an unset config attribute.
func configFromRemote(ctx context.Context, rc remoteCard) (types.Object, diag.Diagnostics) {
	cm := configModel{Autoadvance: types.StringNull(), ResumeTimeout: types.Int64Null(),
		Shuffle: types.ListNull(types.ObjectType{AttrTypes: shuffleTypes})}
	if rc.Autoadvance != nil {
		cm.Autoadvance = types.StringValue(*rc.Autoadvance)
	}
	if rc.Resume != nil {
		cm.ResumeTimeout = types.Int64Value(*rc.Resume)
	}
	var diags diag.Diagnostics
	if len(rc.Shuffle) > 0 {
		sh := make([]shuffleModel, len(rc.Shuffle))
		for i, x := range rc.Shuffle {
			sh[i] = shuffleModel{types.Int64Value(x.Start), types.Int64Value(x.End), types.Int64Value(x.Limit)}
		}
		l, d := types.ListValueFrom(ctx, types.ObjectType{AttrTypes: shuffleTypes}, sh)
		diags.Append(d...)
		cm.Shuffle = l
	}
	obj, d := types.ObjectValueFrom(ctx, configTypes, cm)
	diags.Append(d...)
	return obj, diags
}

// fillComputed resolves values left unknown in the plan from the card the
// server now holds; everything the user configured is kept from the plan.
func fillComputed(ctx context.Context, m *cardModel, rc remoteCard, spec cardSpec) diag.Diagnostics {
	var diags diag.Diagnostics
	if m.Description.IsUnknown() {
		m.Description = types.StringValue(rc.Description)
	}
	if m.CoverURL.IsUnknown() {
		m.CoverURL = types.StringValue(rc.CoverURL)
	}
	remoteCfg, d := configFromRemote(ctx, rc)
	diags.Append(d...)
	if m.Config.IsUnknown() || m.Config.IsNull() {
		m.Config = remoteCfg
	} else {
		var planned, remote configModel
		diags.Append(m.Config.As(ctx, &planned, basetypes.ObjectAsOptions{})...)
		diags.Append(remoteCfg.As(ctx, &remote, basetypes.ObjectAsOptions{})...)
		if planned.Autoadvance.IsUnknown() {
			planned.Autoadvance = remote.Autoadvance
		}
		if planned.ResumeTimeout.IsUnknown() {
			planned.ResumeTimeout = remote.ResumeTimeout
		}
		if planned.Shuffle.IsUnknown() {
			planned.Shuffle = remote.Shuffle
		}
		obj, d := types.ObjectValueFrom(ctx, configTypes, planned)
		diags.Append(d...)
		m.Config = obj
	}
	dur, size := spec.totals()
	m.TotalDuration = types.Float64Value(dur)
	m.TotalFileSize = types.Int64Value(size)
	return diags
}

// privateUpdatedAt is the private-state key holding the card's updatedAt as
// last seen by the provider, used to detect app edits made since.
const privateUpdatedAt = "updated_at"

// privateSetter is implemented by the framework's private state on
// Create/Read/Update responses.
type privateSetter interface {
	SetKey(ctx context.Context, key string, value []byte) diag.Diagnostics
}

func storeUpdatedAt(ctx context.Context, p privateSetter, card yoto.Card) diag.Diagnostics {
	if p == nil {
		return nil
	}
	ts := str(card["updatedAt"])
	if ts == "" {
		return p.SetKey(ctx, privateUpdatedAt, nil) // unknown: skip the next check
	}
	b, _ := json.Marshal(ts)
	return p.SetKey(ctx, privateUpdatedAt, b)
}

// resolveUnknowns replaces values that are still unknown with safe empty
// values, so state can always be saved once the card exists.
func resolveUnknowns(ctx context.Context, m *cardModel) {
	if m.Description.IsUnknown() {
		m.Description = types.StringValue("")
	}
	if m.CoverURL.IsUnknown() {
		m.CoverURL = types.StringValue("")
	}
	if m.Config.IsUnknown() {
		m.Config, _ = configFromRemote(ctx, remoteCard{})
	} else if !m.Config.IsNull() {
		var c configModel
		if d := m.Config.As(ctx, &c, basetypes.ObjectAsOptions{UnhandledUnknownAsEmpty: true}); !d.HasError() {
			if c.Autoadvance.IsUnknown() {
				c.Autoadvance = types.StringNull()
			}
			if c.ResumeTimeout.IsUnknown() {
				c.ResumeTimeout = types.Int64Null()
			}
			if c.Shuffle.IsUnknown() {
				c.Shuffle = types.ListNull(types.ObjectType{AttrTypes: shuffleTypes})
			}
			m.Config, _ = types.ObjectValueFrom(ctx, configTypes, c)
		}
	}
	if m.TotalDuration.IsUnknown() {
		m.TotalDuration = types.Float64Value(0)
	}
	if m.TotalFileSize.IsUnknown() {
		m.TotalFileSize = types.Int64Value(0)
	}
}

// postAndReconcile posts doc, then re-reads the card to resolve computed
// values. Once the POST has succeeded nothing here adds an error: an error
// would taint the resource, and a tainted card is planned for replacement
// (which, with allow_delete, deletes a playlist a physical card may be
// linked to). Later problems are reported as warnings instead.
func (r *cardResource) postAndReconcile(ctx context.Context, doc yoto.Card, m *cardModel, spec cardSpec,
	diags *diag.Diagnostics, private privateSetter, saveEarly func(*cardModel) diag.Diagnostics) {
	posted, err := r.client.PostContent(ctx, doc)
	if err != nil {
		diags.AddError("Saving card failed", err.Error())
		return
	}
	id := posted.CardID()
	if id == "" {
		id = m.CardID.ValueString()
	}
	if id == "" {
		diags.AddError("Saving card failed", "the API response did not include a cardId")
		return
	}
	m.CardID = types.StringValue(id)
	m.ID = m.CardID
	if saveEarly != nil {
		// Record the new card id before anything else can go wrong.
		early := *m
		resolveUnknowns(ctx, &early)
		early.TotalDuration, early.TotalFileSize = types.Float64Value(0), types.Int64Value(0)
		if d := saveEarly(&early); d.HasError() {
			diags.Append(d...)
			return
		}
	}
	current, err := r.client.GetContent(ctx, id)
	if err != nil {
		diags.AddWarning("Could not re-read card after saving", err.Error())
		current = assumeSaved(doc, posted)
	}
	for _, dg := range fillComputed(ctx, m, parseCard(current), spec) {
		diags.AddWarning(dg.Summary(), dg.Detail())
	}
	resolveUnknowns(ctx, m)
	diags.Append(storeUpdatedAt(ctx, private, current)...)
}

// assumeSaved stands in for the card after a successful POST whose re-read
// failed: the document that was sent, with the updatedAt from the POST
// response. Without one, updatedAt is cleared rather than kept: doc carries
// the pre-update value, and storing that would make the next update without
// a refresh (`apply -refresh=false`, a saved plan) refuse a card that only
// Terraform changed. An empty value skips that check once instead.
func assumeSaved(doc, posted yoto.Card) yoto.Card {
	current := yoto.Card(copyCard(doc))
	if ts := str(posted["updatedAt"]); ts != "" {
		current["updatedAt"] = ts
	} else {
		delete(current, "updatedAt")
	}
	return current
}

// guardUpdate decides whether an update may be posted on top of current.
// It refuses a soft-deleted card (a POST would resend it with deleted: true)
// and a card edited since Terraform last read it (seen is the private
// updatedAt from the last read or write), e.g. with `apply -refresh=false`
// or a saved plan applied later.
func guardUpdate(id string, seen []byte, current yoto.Card) (summary, detail string, ok bool) {
	if parseCard(current).Deleted {
		return "Card was deleted on Yoto",
			fmt.Sprintf("Card %s was deleted (for example in the Yoto app) after Terraform last read it, and a deleted card cannot be restored. "+
				"Run `terraform apply` again: the card will be dropped from state and a new one planned.", id), false
	}
	var ts string
	if len(seen) == 0 || json.Unmarshal(seen, &ts) != nil || ts == "" {
		return "", "", true
	}
	if now := str(current["updatedAt"]); now != "" && now != ts {
		return "Card changed on Yoto since the last refresh",
			fmt.Sprintf("Card %s was modified at %s, after Terraform last read it (%s). Nothing was saved, to avoid overwriting that change. "+
				"Run `terraform plan` or `apply` again to see it as drift.", id, now, ts), false
	}
	return "", "", true
}

func (r *cardResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var m cardModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	spec, d := specFromPlan(ctx, m)
	resp.Diagnostics.Append(d...)
	if resp.Diagnostics.HasError() {
		return
	}
	save := func(mm *cardModel) diag.Diagnostics { return resp.State.Set(ctx, mm) }
	r.postAndReconcile(ctx, buildCard(nil, "", spec), &m, spec, &resp.Diagnostics, resp.Private, save)
	if m.CardID.IsUnknown() || m.CardID.IsNull() || resp.Diagnostics.HasError() {
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &m)...)
}

func (r *cardResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var m cardModel
	resp.Diagnostics.Append(req.State.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	id := m.CardID.ValueString()
	if id == "" {
		id = m.ID.ValueString()
	}
	card, err := r.client.GetContent(ctx, id)
	if yoto.IsNotFound(err) {
		resp.Diagnostics.AddWarning("Card no longer exists", fmt.Sprintf("Card %s was not found on Yoto and was removed from state.", id))
		resp.State.RemoveResource(ctx)
		return
	}
	if err != nil {
		resp.Diagnostics.AddError("Reading card failed", err.Error())
		return
	}
	rc := parseCard(card)
	if rc.Deleted {
		resp.Diagnostics.AddWarning("Card was deleted", fmt.Sprintf("Card %s is marked deleted on Yoto and was removed from state.", id))
		resp.State.RemoveResource(ctx)
		return
	}
	m.ID = types.StringValue(id)
	m.CardID = types.StringValue(id)
	m.Title = types.StringValue(rc.Title)
	m.Description = types.StringValue(rc.Description)
	m.CoverURL = types.StringValue(rc.CoverURL)
	cfg, d := configFromRemote(ctx, rc)
	resp.Diagnostics.Append(d...)
	m.Config = cfg
	chs, d := chaptersFromRemote(ctx, rc, m.Chapters)
	resp.Diagnostics.Append(d...)
	m.Chapters = chs
	if m.AllowDelete.IsNull() {
		m.AllowDelete = types.BoolValue(false)
	}
	// Totals come from the chapters value just built (which reuses prior
	// audio objects), so they match what ModifyPlan computes from config.
	if spec, d := specFromPlan(ctx, m); !d.HasError() {
		dur, size := spec.totals()
		m.TotalDuration = types.Float64Value(dur)
		m.TotalFileSize = types.Int64Value(size)
	}
	if resp.Diagnostics.HasError() {
		return
	}
	resp.Diagnostics.Append(storeUpdatedAt(ctx, resp.Private, card)...)
	resp.Diagnostics.Append(resp.State.Set(ctx, &m)...)
}

func (r *cardResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var m, state cardModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &m)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	id := state.CardID.ValueString()
	m.CardID = types.StringValue(id)
	m.ID = m.CardID
	// Only allow_delete changed: nothing to send to Yoto.
	if m.Title.Equal(state.Title) && m.Description.Equal(state.Description) && m.CoverURL.Equal(state.CoverURL) &&
		m.Config.Equal(state.Config) && m.Chapters.Equal(state.Chapters) {
		// Keep planned totals (ModifyPlan computes them); fall back to state.
		if m.TotalDuration.IsUnknown() {
			m.TotalDuration = state.TotalDuration
		}
		if m.TotalFileSize.IsUnknown() {
			m.TotalFileSize = state.TotalFileSize
		}
		resp.Diagnostics.Append(resp.State.Set(ctx, &m)...)
		return
	}
	spec, d := specFromPlan(ctx, m)
	resp.Diagnostics.Append(d...)
	if resp.Diagnostics.HasError() {
		return
	}
	current, err := r.client.GetContent(ctx, id)
	if err != nil {
		resp.Diagnostics.AddError("Reading card before update failed", err.Error())
		return
	}
	seen, d := req.Private.GetKey(ctx, privateUpdatedAt)
	resp.Diagnostics.Append(d...)
	if summary, detail, ok := guardUpdate(id, seen, current); !ok {
		resp.Diagnostics.AddError(summary, detail)
		return
	}
	r.postAndReconcile(ctx, buildCard(current, id, spec), &m, spec, &resp.Diagnostics, resp.Private, nil)
	if resp.Diagnostics.HasError() {
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &m)...)
}

func (r *cardResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var m cardModel
	resp.Diagnostics.Append(req.State.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if !m.AllowDelete.ValueBool() {
		resp.Diagnostics.AddWarning("Card kept on Yoto",
			fmt.Sprintf("Card %s (%q) was removed from Terraform state but not deleted, because allow_delete is false. "+
				"Delete it in the Yoto app, or set allow_delete = true and apply before destroying.", m.CardID.ValueString(), m.Title.ValueString()))
		return
	}
	err := r.client.DeleteContent(ctx, m.CardID.ValueString())
	if err != nil && !yoto.IsNotFound(err) {
		resp.Diagnostics.AddError("Deleting card failed", err.Error())
	}
}

func (r *cardResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	id := strings.TrimSpace(req.ID)
	if !regexp.MustCompile(`^[A-Za-z0-9]{5}$`).MatchString(id) {
		resp.Diagnostics.AddError("Invalid card id", fmt.Sprintf("Expected a 5-character Yoto card id, got %q.", req.ID))
		return
	}
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), id)...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("card_id"), id)...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("allow_delete"), false)...)
}
