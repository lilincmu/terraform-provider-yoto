// Package provider implements the Terraform provider for Yoto MYO cards.
package provider

import (
	"context"
	"os"
	"strconv"
	"time"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/provider"
	"github.com/hashicorp/terraform-plugin-framework/provider/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/lilincmu/terraform-provider-yoto/internal/auth"
	"github.com/lilincmu/terraform-provider-yoto/internal/yoto"
)

var _ provider.Provider = (*yotoProvider)(nil)

type yotoProvider struct {
	version string
}

// New returns a provider factory.
func New(version string) func() provider.Provider {
	return func() provider.Provider { return &yotoProvider{version: version} }
}

type providerModel struct {
	ClientID        types.String `tfsdk:"client_id"`
	CredentialsFile types.String `tfsdk:"credentials_file"`
}

func (p *yotoProvider) Metadata(_ context.Context, _ provider.MetadataRequest, resp *provider.MetadataResponse) {
	resp.TypeName = "yoto"
	resp.Version = p.version
}

func (p *yotoProvider) Schema(_ context.Context, _ provider.SchemaRequest, resp *provider.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "Manage Yoto *Make Your Own* playlist cards. Works with Yoto.\n\n" +
			"**Unofficial, community-maintained provider. It is an independent, third-party tool that uses the Yoto API, " +
			"and is not affiliated with, endorsed by or supported by Yoto Limited.**\n\n" +
			"Authenticate once with `terraform-provider-yoto login`, using your own public client registered at " +
			"[yoto.dev](https://yoto.dev); the provider then refreshes tokens from the credentials file. " +
			"See the [README](https://github.com/lilincmu/terraform-provider-yoto#readme) for setup. " +
			"You are responsible for having the rights to any audio and images you upload.",
		Attributes: map[string]schema.Attribute{
			"client_id": schema.StringAttribute{
				Optional: true,
				MarkdownDescription: "Yoto app client id used to refresh tokens. Defaults to `YOTO_CLIENT_ID`, " +
					"then to the client id stored in the credentials file at login.",
			},
			"credentials_file": schema.StringAttribute{
				Optional: true,
				MarkdownDescription: "Path of the token file written by `terraform-provider-yoto login`. " +
					"Defaults to `YOTO_CREDENTIALS_FILE`, then `~/.config/yoto/credentials.json`.",
			},
		},
	}
}

// clientData is handed to resources and data sources.
type clientData struct {
	client *yoto.Client
}

func (p *yotoProvider) Configure(ctx context.Context, req provider.ConfigureRequest, resp *provider.ConfigureResponse) {
	var cfg providerModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &cfg)...)
	if resp.Diagnostics.HasError() {
		return
	}
	clientID := os.Getenv("YOTO_CLIENT_ID")
	if !cfg.ClientID.IsNull() && !cfg.ClientID.IsUnknown() {
		clientID = cfg.ClientID.ValueString()
	}
	path := os.Getenv("YOTO_CREDENTIALS_FILE")
	if !cfg.CredentialsFile.IsNull() && !cfg.CredentialsFile.IsUnknown() {
		path = cfg.CredentialsFile.ValueString()
	}
	if path == "" {
		var err error
		path, err = auth.DefaultCredentialsFile()
		if err != nil {
			resp.Diagnostics.AddError("Cannot determine credentials file", err.Error())
			return
		}
	}
	path = auth.ExpandPath(path)
	if _, err := os.Stat(path); err != nil {
		resp.Diagnostics.AddError("Yoto credentials not found",
			"Could not read "+path+": "+err.Error()+"\n\nRun `terraform-provider-yoto login --client-id <id>` first.")
		return
	}
	// Tokens are fetched lazily, so `terraform validate` and plans with no
	// API calls never consume a refresh token.
	ts := &auth.FileTokenSource{Path: path, ClientID: clientID, OAuth: &auth.OAuth{BaseURL: os.Getenv("YOTO_AUTH_URL")}}
	client := &yoto.Client{
		BaseURL:    os.Getenv("YOTO_API_URL"),
		Tokens:     ts,
		MaxRetries: 4,
		UserAgent:  "terraform-provider-yoto/" + p.version,
	}
	// Test hook: shorter retry backoff against the fake API.
	if ms, err := strconv.Atoi(os.Getenv("YOTO_RETRY_BASE_MS")); err == nil && ms > 0 {
		client.RetryBase = time.Duration(ms) * time.Millisecond
	}
	data := &clientData{client: client}
	resp.ResourceData = data
	resp.DataSourceData = data
}

func (p *yotoProvider) Resources(context.Context) []func() resource.Resource {
	return []func() resource.Resource{
		NewAudioResource,
		NewCoverImageResource,
		NewIconResource,
		NewCardResource,
	}
}

func (p *yotoProvider) DataSources(context.Context) []func() datasource.DataSource {
	return []func() datasource.DataSource{
		NewCardsDataSource,
		NewPublicIconsDataSource,
	}
}
