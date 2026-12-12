// terraform-provider-yoto manages Yoto "Make Your Own" playlist cards.
//
// Run with no arguments it serves the Terraform plugin protocol. Subcommands:
//
//	terraform-provider-yoto login [--client-id ID] [--credentials-file PATH] [--no-browser]
package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"os"
	"os/signal"

	"github.com/hashicorp/terraform-plugin-framework/providerserver"

	"github.com/lilincmu/terraform-provider-yoto/internal/auth"
	"github.com/lilincmu/terraform-provider-yoto/internal/provider"
)

// Format the examples and regenerate docs/ from the schema, templates/ and
// examples/ (run with `make generate`).
//go:generate terraform fmt -recursive ./examples/
//go:generate go tool tfplugindocs generate --provider-name yoto

// version and commit are set by goreleaser (see .goreleaser.yml).
var (
	version = "dev"
	commit  = "none"
)

func main() {
	if len(os.Args) > 1 {
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
		defer stop()
		var err error
		switch os.Args[1] {
		case "login":
			err = runLogin(ctx, os.Args[2:])
		case "version", "--version":
			fmt.Println(version, commit)
			return
		default:
			// Fall through to plugin serving (e.g. -debug).
			serve()
			return
		}
		if err != nil {
			fmt.Fprintln(os.Stderr, "error:", err)
			os.Exit(1)
		}
		return
	}
	serve()
}

func serve() {
	var debug bool
	flag.BoolVar(&debug, "debug", false, "run with support for debuggers like delve")
	flag.Parse()
	err := providerserver.Serve(context.Background(), provider.New(version), providerserver.ServeOpts{
		Address: "registry.terraform.io/lilincmu/yoto",
		Debug:   debug,
	})
	if err != nil {
		log.Fatal(err)
	}
}

func credentialsPath(flagVal string) (string, error) {
	if flagVal != "" {
		return auth.ExpandPath(flagVal), nil
	}
	if v := os.Getenv("YOTO_CREDENTIALS_FILE"); v != "" {
		return auth.ExpandPath(v), nil
	}
	return auth.DefaultCredentialsFile()
}

func runLogin(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("login", flag.ContinueOnError)
	clientID := fs.String("client-id", os.Getenv("YOTO_CLIENT_ID"), "Yoto app client id (env YOTO_CLIENT_ID; default: the one saved by the last login)")
	credFile := fs.String("credentials-file", "", "where to write tokens (default ~/.config/yoto/credentials.json, env YOTO_CREDENTIALS_FILE)")
	noBrowser := fs.Bool("no-browser", false, "print the login URL instead of opening a browser")
	if err := fs.Parse(args); err != nil {
		return err
	}
	path, err := credentialsPath(*credFile)
	if err != nil {
		return err
	}
	creds, err := auth.Login(ctx, auth.LoginOptions{
		ClientID:    auth.LoginClientID(*clientID, path),
		AuthBaseURL: os.Getenv("YOTO_AUTH_URL"),
		OpenBrowser: !*noBrowser,
		Out:         os.Stdout,
	})
	if err != nil {
		return err
	}
	if err := auth.WriteCredentials(path, creds); err != nil {
		return err
	}
	fmt.Printf("Logged in. Tokens saved to %s (mode 0600). Granted scopes: %s\n", path, creds.Scope)
	return nil
}
