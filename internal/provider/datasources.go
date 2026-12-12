package provider

import (
	"context"
	"sort"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/lilincmu/terraform-provider-yoto/internal/yoto"
)

// ---------------------------------------------------------------- yoto_cards

var _ datasource.DataSourceWithConfigure = (*cardsDataSource)(nil)

// NewCardsDataSource returns the yoto_cards data source.
func NewCardsDataSource() datasource.DataSource { return &cardsDataSource{} }

type cardsDataSource struct{ client *yoto.Client }

type cardsModel struct {
	ID    types.String       `tfsdk:"id"`
	Cards []cardSummaryModel `tfsdk:"cards"`
}

type cardSummaryModel struct {
	CardID      types.String  `tfsdk:"card_id"`
	Title       types.String  `tfsdk:"title"`
	Description types.String  `tfsdk:"description"`
	CoverURL    types.String  `tfsdk:"cover_url"`
	Duration    types.Float64 `tfsdk:"duration"`
	CreatedAt   types.String  `tfsdk:"created_at"`
	UpdatedAt   types.String  `tfsdk:"updated_at"`
}

func (d *cardsDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_cards"
}

func (d *cardsDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "Lists your Make Your Own cards (useful to find a `card_id` to import).",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{Computed: true},
			"cards": schema.ListNestedAttribute{
				Computed: true,
				NestedObject: schema.NestedAttributeObject{Attributes: map[string]schema.Attribute{
					"card_id":     schema.StringAttribute{Computed: true},
					"title":       schema.StringAttribute{Computed: true},
					"description": schema.StringAttribute{Computed: true},
					"cover_url":   schema.StringAttribute{Computed: true},
					"duration":    schema.Float64Attribute{Computed: true, MarkdownDescription: "Total duration in seconds."},
					"created_at":  schema.StringAttribute{Computed: true},
					"updated_at":  schema.StringAttribute{Computed: true},
				}},
			},
		},
	}
}

func (d *cardsDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
	d.client = configureClient(req.ProviderData, &resp.Diagnostics)
}

func (d *cardsDataSource) Read(ctx context.Context, _ datasource.ReadRequest, resp *datasource.ReadResponse) {
	cards, err := d.client.ListMyContent(ctx)
	if err != nil {
		resp.Diagnostics.AddError("Listing cards failed", err.Error())
		return
	}
	m := cardsModel{ID: types.StringValue("mine"), Cards: []cardSummaryModel{}}
	for _, c := range cards {
		if c.Deleted {
			continue
		}
		m.Cards = append(m.Cards, cardSummaryModel{
			CardID: types.StringValue(c.CardID), Title: types.StringValue(c.Title),
			Description: types.StringValue(c.Metadata.Description), CoverURL: types.StringValue(c.Metadata.Cover.ImageL),
			Duration:  types.Float64Value(c.Metadata.Media.Duration),
			CreatedAt: types.StringValue(c.CreatedAt), UpdatedAt: types.StringValue(c.UpdatedAt),
		})
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &m)...)
}

// --------------------------------------------------------- yoto_public_icons

var _ datasource.DataSourceWithConfigure = (*publicIconsDataSource)(nil)

// NewPublicIconsDataSource returns the yoto_public_icons data source.
func NewPublicIconsDataSource() datasource.DataSource { return &publicIconsDataSource{} }

type publicIconsDataSource struct{ client *yoto.Client }

type publicIconsModel struct {
	ID     types.String      `tfsdk:"id"`
	Search types.String      `tfsdk:"search"`
	Tag    types.String      `tfsdk:"tag"`
	Icons  []publicIconModel `tfsdk:"icons"`
	ByName types.Map         `tfsdk:"by_title"`
}

type publicIconModel struct {
	MediaID types.String `tfsdk:"media_id"`
	Icon    types.String `tfsdk:"icon"`
	Title   types.String `tfsdk:"title"`
	URL     types.String `tfsdk:"url"`
	Tags    []string     `tfsdk:"tags"`
}

func (d *publicIconsDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_public_icons"
}

func (d *publicIconsDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "Yoto's library of public 16x16 display icons, optionally filtered.",
		Attributes: map[string]schema.Attribute{
			"id":     schema.StringAttribute{Computed: true},
			"search": schema.StringAttribute{Optional: true, MarkdownDescription: "Case-insensitive substring match on the title."},
			"tag":    schema.StringAttribute{Optional: true, MarkdownDescription: "Only icons with this public tag (case-insensitive)."},
			"icons": schema.ListNestedAttribute{
				Computed: true,
				NestedObject: schema.NestedAttributeObject{Attributes: map[string]schema.Attribute{
					"media_id": schema.StringAttribute{Computed: true},
					"icon":     schema.StringAttribute{Computed: true, MarkdownDescription: "`yoto:#<media_id>`, for a chapter or track `icon`."},
					"title":    schema.StringAttribute{Computed: true},
					"url":      schema.StringAttribute{Computed: true},
					"tags":     schema.ListAttribute{Computed: true, ElementType: types.StringType},
				}},
			},
			"by_title": schema.MapAttribute{
				Computed: true, ElementType: types.StringType,
				MarkdownDescription: "Lower-cased title to icon reference (first match wins), e.g. `data.yoto_public_icons.all.by_title[\"moon\"]`.",
			},
		},
	}
}

func (d *publicIconsDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
	d.client = configureClient(req.ProviderData, &resp.Diagnostics)
}

func (d *publicIconsDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	var m publicIconsModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	icons, err := d.client.ListPublicIcons(ctx)
	if err != nil {
		resp.Diagnostics.AddError("Listing public icons failed", err.Error())
		return
	}
	search := strings.ToLower(m.Search.ValueString())
	tag := strings.ToLower(m.Tag.ValueString())
	m.Icons = []publicIconModel{}
	byTitle := map[string]string{}
	for _, ic := range icons {
		if search != "" && !strings.Contains(strings.ToLower(ic.Title), search) {
			continue
		}
		if tag != "" && !hasTag(ic.PublicTags, tag) {
			continue
		}
		ref := "yoto:#" + ic.MediaID
		tags := ic.PublicTags
		if tags == nil {
			tags = []string{}
		}
		m.Icons = append(m.Icons, publicIconModel{
			MediaID: types.StringValue(ic.MediaID), Icon: types.StringValue(ref), Title: types.StringValue(ic.Title),
			URL: types.StringValue(ic.URLString()), Tags: tags,
		})
		k := strings.ToLower(ic.Title)
		if _, dup := byTitle[k]; !dup && k != "" {
			byTitle[k] = ref
		}
	}
	sort.SliceStable(m.Icons, func(i, j int) bool { return m.Icons[i].Title.ValueString() < m.Icons[j].Title.ValueString() })
	mv, diags := types.MapValueFrom(ctx, types.StringType, byTitle)
	resp.Diagnostics.Append(diags...)
	m.ByName = mv
	m.ID = types.StringValue("public:" + search + ":" + tag)
	resp.Diagnostics.Append(resp.State.Set(ctx, &m)...)
}

func hasTag(tags []string, want string) bool {
	for _, t := range tags {
		if strings.ToLower(t) == want {
			return true
		}
	}
	return false
}
