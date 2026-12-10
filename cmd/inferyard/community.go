package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"strings"
	"time"

	"inferyard/internal/community"
)

func runAuth(args []string) int {
	if len(args) == 0 {
		return emitArgumentError("auth", "expected subcommand: login | status | logout")
	}
	if isHelpArg(args[0]) {
		_, _ = fmt.Fprintln(os.Stdout, "usage: inferyard auth <login | status | logout> [options]")
		return exitOK
	}
	switch args[0] {
	case "status":
		fs := flag.NewFlagSet("auth status", flag.ContinueOnError)
		if code, ok := parseFlagSet(fs, "auth status", args[1:]); !ok {
			return code
		}
		if fs.NArg() > 0 {
			return emitArgumentError("auth status", "unexpected arguments")
		}
		st := community.CLIAuthStatus()
		status := "unauthenticated"
		if st.Authenticated {
			status = "authenticated"
		}
		return emitOK("auth status", status, st)
	case "logout":
		fs := flag.NewFlagSet("auth logout", flag.ContinueOnError)
		if code, ok := parseFlagSet(fs, "auth logout", args[1:]); !ok {
			return code
		}
		if fs.NArg() > 0 {
			return emitArgumentError("auth logout", "unexpected arguments")
		}
		res, err := community.LogoutWithResult()
		if err != nil {
			return emitIOError("auth logout", err)
		}
		return emitOK("auth logout", "logged_out", res)
	case "login":
		return runAuthLogin(args[1:])
	default:
		return emitArgumentError("auth", "unknown subcommand: "+args[0])
	}
}

func runAuthLogin(args []string) int {
	fs := flag.NewFlagSet("auth login", flag.ContinueOnError)
	timeoutSec := fs.Float64("timeout-seconds", 180.0, "OAuth login timeout in seconds")
	if code, ok := parseFlagSet(fs, "auth login", args); !ok {
		return code
	}
	if fs.NArg() > 0 {
		return emitArgumentError("auth login", "unexpected positional arguments")
	}
	if *timeoutSec <= 0 {
		return emitArgumentError("auth login", "--timeout-seconds must be positive")
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Duration(*timeoutSec*float64(time.Second)))
	defer cancel()
	creds, err := community.LoginWithGitHub(ctx, community.OpenBrowser, nil)
	if err != nil {
		return emitBlocked("auth login", "auth login", err.Error())
	}
	return emitOK("auth login", "authenticated", map[string]any{
		"authenticated":    true,
		"user_id":          creds.UserID,
		"github_login":     creds.GitHubLogin,
		"credentials_path": community.AuthCredentialsPath(),
		"workspace_url":    community.WebsiteURL() + "/me",
	})
}

func runSubmit(args []string) int {
	fs := flag.NewFlagSet("submit", flag.ContinueOnError)
	runPath := fs.String("run", "", "sealed run directory path (required)")
	artifactID := fs.String("artifact-id", "", "optional explicit catalog artifact ID")
	visibility := fs.String("visibility", "public", "submission visibility: public | anonymous")
	note := fs.String("note", "", "optional note (<= 280 UTF-16 code units)")
	modelsDir := fs.String("models-dir", "", "optional models directory")
	dryRun := fs.Bool("dry-run", false, "preview submission payload without uploading")
	if code, ok := parseFlagSet(fs, "submit", args); !ok {
		return code
	}
	if fs.NArg() > 0 {
		return emitArgumentError("submit", "unexpected positional arguments")
	}
	trimmedRun := canonicalPath(*runPath)
	if trimmedRun == "" {
		return emitArgumentError("submit", "--run is required")
	}
	trimmedModels := canonicalPath(*modelsDir)
	opts := community.ProjectOptions{
		Visibility:   strings.TrimSpace(*visibility),
		Note:         *note,
		ArtifactID:   strings.TrimSpace(*artifactID),
		ModelsDir:    trimmedModels,
		TruncateNote: false,
	}
	res, err := community.SubmitRunDir(context.Background(), trimmedRun, opts, *dryRun, nil)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) && trimmedModels != "" && strings.Contains(err.Error(), "model catalog") {
			return emitIOError("submit", err)
		}
		return emitBlocked("submit", "submit", err.Error())
	}
	status := "submitted"
	if *dryRun {
		status = "previewed"
	} else if res.Outcome != "" {
		status = res.Outcome
	} else if res.Status != "" {
		status = res.Status
	}
	return emitOK("submit", status, res)
}
