package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"time"

	"github.com/spf13/cobra"

	"github.com/Joessst-Dev/fft-cli/internal/auth"
	"github.com/Joessst-Dev/fft-cli/internal/client"
	"github.com/Joessst-Dev/fft-cli/internal/config"
	"github.com/Joessst-Dev/fft-cli/internal/secrets"
)

const authLong = `Inspect and renew the credentials fft signs in with.

fulfillmenttools has no login endpoint: authentication happens against Google
Identity Platform (Firebase), and only the resulting id token is ever sent to
your tenant. fft signs in with your stored password, caches the id token, and
refreshes it before it expires — so under normal use you never run these
commands at all.

The Firebase Web API key is kept in the keychain alongside your credentials and
never written to the config file. It grants nothing on its own, and fft will not
send it anywhere but Google.`

func newAuthCmd(deps *Deps) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "auth",
		Short: "Inspect and renew credentials",
		Long:  authLong,
		Args:  usageArgs(cobra.NoArgs),

		RunE: func(cmd *cobra.Command, _ []string) error { return cmd.Help() },
	}

	cmd.AddCommand(
		newAuthWhoamiCmd(deps),
		newAuthStatusCmd(deps),
		newAuthTokenCmd(deps),
		newAuthRefreshCmd(deps),
	)

	return cmd
}

// newTokenSource builds the TokenSource for a project.
//
// A project with a password signs in and refreshes for itself. A project with
// only an id token — FFT_ID_TOKEN, the CI job that authenticated elsewhere — uses
// it as it is: there is nothing behind it to renew from, and pretending otherwise
// would fail later and less clearly.
func newTokenSource(project config.Project, store secrets.Store, now func() time.Time, debug io.Writer) (auth.TokenSource, error) {
	password, err := lookupSecret(store, project.Name, secrets.KindPassword)
	if err != nil {
		return nil, err
	}

	if password == "" {
		idToken, err := lookupSecret(store, project.Name, secrets.KindIDToken)
		if err != nil {
			return nil, err
		}
		if idToken != "" {
			return auth.StaticTokenSource(idToken), nil
		}
		return nil, config.NewError(
			fmt.Errorf("no credential is stored for project %q", project.Name),
			fmt.Sprintf("Run 'fft project add %s --force' to store one.", project.Name),
		)
	}

	authClient, err := auth.NewClient(project.FirebaseAPIKey, debugOption(debug)...)
	if err != nil {
		return nil, config.NewError(
			fmt.Errorf("project %q: %w", project.Name, err),
			fmt.Sprintf("Run 'fft project add %s --force' and give the Firebase Web API key.", project.Name),
		)
	}
	return auth.NewFirebaseTokenSource(authClient, project, store, now), nil
}

// lookupSecret reads one secret, treating "there is none" as an empty string
// rather than as a failure: the caller is deciding *which* credential exists, and
// a missing one is an answer.
func lookupSecret(store secrets.Store, project, kind string) (string, error) {
	value, err := store.Get(secrets.Key(project, kind))
	switch {
	case errors.Is(err, secrets.ErrNotFound):
		return "", nil
	case err != nil:
		return "", fmt.Errorf("read the %s for project %q: %w", kind, project, err)
	}
	return value, nil
}

// verifyCredentials is the real [VerifyFunc]: it signs in against Google and
// returns the email address that actually worked.
//
// `fft project add` runs this before it writes anything, so a project that cannot
// authenticate is never persisted — and the address fft guessed at from the
// username is replaced by the one Google confirmed.
func verifyCredentials(ctx context.Context, project config.Project, password string, debug io.Writer) (string, error) {
	authClient, err := auth.NewClient(project.FirebaseAPIKey, debugOption(debug)...)
	if err != nil {
		return "", err
	}

	tok, err := authClient.SignIn(ctx, project.Email, password)
	if err != nil {
		return "", err
	}
	return tok.Email, nil
}

// apiClient builds the API client for a project. source may be nil, which yields an
// unauthenticated client — what `fft ping` uses.
func (d *Deps) apiClient(project config.Project, source auth.TokenSource) (*client.Client, error) {
	opts := []client.Option{client.WithRetry(d.Retry)}
	if source != nil {
		opts = append(opts, client.WithTokenSource(source))
	}
	if d.Debug != nil {
		opts = append(opts, client.WithDebug(d.Debug))
	}
	if d.run != nil || d.observeStatus != nil {
		opts = append(opts, client.WithObserver(d.observe))
	}

	apiClient, err := client.New(project.BaseURL, opts...)
	if err != nil {
		return nil, err
	}
	return apiClient, nil
}

// debugOption turns --debug into an auth option. Google's traffic is where the
// password and the API key actually travel, so it is the traffic most worth being
// able to see — and the traffic whose dump most needs redacting.
func debugOption(debug io.Writer) []auth.Option {
	if debug == nil {
		return nil
	}
	return []auth.Option{auth.WithDebug(debug)}
}

// authSession is the active project and the TokenSource that signs in to it.
type authSession struct {
	project config.Project
	source  auth.TokenSource
}

// tokenSource resolves the active project and its TokenSource together, which is
// the first thing every authenticated command needs.
func (d *Deps) tokenSource() (authSession, error) {
	project, err := d.ActiveProject()
	if err != nil {
		return authSession{}, err
	}

	build := func() (auth.TokenSource, error) {
		return d.NewTokenSource(project, d.Secrets, d.Clock, d.Debug)
	}
	// A run with --debug builds a source of its own: the shared one would trace to
	// the stderr of whichever run built it, and this run's trace would not show the
	// sign-in it is being asked to show.
	var source auth.TokenSource
	if d.tokens != nil && d.Debug == nil {
		source, err = d.tokens.source(project, build)
	} else {
		source, err = build()
	}
	if err != nil {
		return authSession{}, err
	}
	return authSession{project: project, source: source}, nil
}
