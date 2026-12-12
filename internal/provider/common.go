package provider

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"mime"
	"os"
	"path/filepath"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/lilincmu/terraform-provider-yoto/internal/yoto"
)

// configureClient extracts the API client from provider data.
func configureClient(providerData any, diags *diag.Diagnostics) *yoto.Client {
	if providerData == nil {
		return nil // provider not configured yet (e.g. validate)
	}
	d, ok := providerData.(*clientData)
	if !ok {
		diags.AddError("Unexpected provider data", fmt.Sprintf("got %T", providerData))
		return nil
	}
	return d.client
}

// fileSHA256 hashes a file's contents.
func fileSHA256(p string) (string, error) {
	f, err := os.Open(p)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

var extTypes = map[string]string{
	".mp3": "audio/mpeg", ".m4a": "audio/mp4", ".m4b": "audio/mp4", ".aac": "audio/aac",
	".wav": "audio/wav", ".flac": "audio/flac", ".ogg": "audio/ogg", ".opus": "audio/ogg",
	".aiff": "audio/aiff", ".aif": "audio/aiff",
	".png": "image/png", ".jpg": "image/jpeg", ".jpeg": "image/jpeg", ".gif": "image/gif", ".webp": "image/webp",
}

// contentTypeFor guesses a MIME type from a file extension.
func contentTypeFor(p string) string {
	ext := strings.ToLower(filepath.Ext(p))
	if t, ok := extTypes[ext]; ok {
		return t
	}
	if t := mime.TypeByExtension(ext); t != "" {
		return t
	}
	return "application/octet-stream"
}

// planSourceHash fills `source_hash` in the plan from the file when the user
// did not set it, so content changes force a new upload. It is shared by
// yoto_audio, yoto_cover_image and yoto_icon.
func planSourceHash(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	if req.Plan.Raw.IsNull() { // destroy
		return
	}
	var file, cfgHash types.String
	resp.Diagnostics.Append(req.Plan.GetAttribute(ctx, path.Root("file"), &file)...)
	resp.Diagnostics.Append(req.Config.GetAttribute(ctx, path.Root("source_hash"), &cfgHash)...)
	if resp.Diagnostics.HasError() || !cfgHash.IsNull() || file.IsUnknown() || file.IsNull() {
		return
	}
	sum, err := fileSHA256(file.ValueString())
	if err != nil {
		if !req.State.Raw.IsNull() {
			// Already uploaded: a missing local copy must not block plans.
			var old types.String
			resp.Diagnostics.Append(req.State.GetAttribute(ctx, path.Root("source_hash"), &old)...)
			resp.Diagnostics.Append(resp.Plan.SetAttribute(ctx, path.Root("source_hash"), old)...)
			resp.Diagnostics.AddAttributeWarning(path.Root("file"), "Local file unavailable",
				"Keeping the already uploaded copy: "+err.Error())
			return
		}
		resp.Diagnostics.AddAttributeError(path.Root("file"), "Cannot read file", err.Error())
		return
	}
	resp.Diagnostics.Append(resp.Plan.SetAttribute(ctx, path.Root("source_hash"), "sha256:"+sum)...)
	if !req.State.Raw.IsNull() {
		var old types.String
		resp.Diagnostics.Append(req.State.GetAttribute(ctx, path.Root("source_hash"), &old)...)
		if old.ValueString() != "sha256:"+sum {
			resp.RequiresReplace = append(resp.RequiresReplace, path.Root("source_hash"))
		}
	}
}

// stateOnlyDeleteWarning is shown when a media resource is destroyed.
func stateOnlyDeleteWarning(d *diag.Diagnostics, what string) {
	d.AddWarning(what+" left on Yoto",
		"The Yoto API has no delete endpoint for uploaded media, so this "+what+" was only removed from Terraform state. "+
			"It stays in your Yoto account and any card still referencing it keeps working.")
}

// copyPlanToState is the Update for resources whose only updatable
// attributes are local (paths, timeouts).
func copyPlanToState(ctx context.Context, plan tfsdk.Plan, state *tfsdk.State, d *diag.Diagnostics) {
	d.Append(state.Set(ctx, plan.Raw)...)
}
