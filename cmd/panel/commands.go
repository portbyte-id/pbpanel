package main

import (
	"context"
	"fmt"
	"io"

	"github.com/portbyte-id/server-panel/internal/osdep"
	"github.com/portbyte-id/server-panel/internal/store"
	"github.com/portbyte-id/server-panel/internal/version"
)

// commandSet is the single list of subcommands, in the order they appear in the
// help text.
func commandSet(stdout io.Writer) []*command {
	return []*command{
		{
			name:    "serve",
			summary: "run the panel daemon",
			usage:   "pbp serve",
			maxArgs: -1,
			run:     serve,
		},
		{
			name:    "install",
			summary: "install the panel on this host",
			usage:   "pbp install",
			run: func(ctx context.Context, _ []string) error {
				return installPanel(ctx, stdout)
			},
		},
		{
			name:    "upgrade",
			summary: "download the latest release, replace the binary and migrate",
			usage:   "pbp upgrade [--local | --version <tag>] [--status-file <path>]",
			// The panel starts this as a unit with `--status-file <path> --version
			// <tag>`: four arguments. upgradePanel validates each option itself.
			maxArgs: 4,
			run: func(ctx context.Context, args []string) error {
				return upgradePanel(ctx, stdout, args)
			},
		},
		{
			// An upgrade asks the candidate binary this before it replaces anything.
			name:    "schema-version",
			summary: "print the newest database schema version this binary knows",
			usage:   "pbp schema-version",
			run: func(_ context.Context, _ []string) error {
				v, err := store.KnownSchema()
				if err != nil {
					return err
				}
				_, err = fmt.Fprintln(stdout, v)
				return err
			},
		},
		{
			name:    "info",
			summary: "show port, URL, version and database path",
			usage:   "pbp info",
			run: func(ctx context.Context, _ []string) error {
				return info(ctx, stdout, databasePath())
			},
		},
		{
			name:    "reset-password",
			summary: "set a new admin password and revoke sessions",
			usage:   "pbp reset-password",
			run: func(ctx context.Context, _ []string) error {
				return resetPassword(ctx, stdout, databasePath())
			},
		},
		{
			name:    "unlock-login",
			summary: "clear failed-login lockouts on the running panel",
			usage:   "pbp unlock-login",
			run: func(ctx context.Context, _ []string) error {
				return unlockLogin(ctx, stdout, databasePath())
			},
		},
		{
			name:    "set",
			summary: "change one setting through the registry validators",
			usage:   "pbp set <key> <value>",
			help:    setHelp,
			minArgs: 2,
			maxArgs: 2,
			run: func(ctx context.Context, args []string) error {
				return setSetting(ctx, stdout, databasePath(), args[0], args[1])
			},
		},
		{
			name:    "backup panel",
			summary: "back up the panel's configuration now",
			usage:   "pbp backup panel",
			run: func(ctx context.Context, _ []string) error {
				return backupPanel(ctx, stdout, defaultLayout())
			},
		},
		{
			name:    "restore panel",
			summary: "restore the panel's configuration from a backup",
			usage:   "pbp restore panel <file> [--keyring <file>] [--keep-network]",
			minArgs: 1,
			maxArgs: 4,
			run: func(ctx context.Context, args []string) error {
				return restorePanel(ctx, stdout, defaultLayout(), args,
					restoreHost{run: &osdep.ExecRunner{}, passphrase: hostPassphrase})
			},
		},
		{
			name:    "firewall restore",
			summary: "restore the saved ruleset at boot",
			usage:   "pbp firewall restore",
			run: func(ctx context.Context, _ []string) error {
				return firewallRestore(ctx, stdout, databasePath())
			},
		},
		{
			name:    "firewall disable",
			summary: "unhook and flush the panel chains from a console",
			usage:   "pbp firewall disable",
			run: func(ctx context.Context, _ []string) error {
				return firewallDisable(ctx, stdout, databasePath())
			},
		},
		{
			name:    "ban list",
			summary: "list the active automatic bans",
			usage:   "pbp ban list",
			run: func(ctx context.Context, _ []string) error {
				return banList(ctx, stdout, databasePath())
			},
		},
		{
			name:    "ban flush",
			summary: "lift every ban and empty the ban sets from a console",
			usage:   "pbp ban flush",
			run: func(ctx context.Context, _ []string) error {
				return banFlush(ctx, stdout, databasePath())
			},
		},
		{
			name:    "unban",
			summary: "lift the bans covering one address",
			usage:   "pbp unban <address>",
			minArgs: 1,
			maxArgs: 1,
			run: func(ctx context.Context, args []string) error {
				return unban(ctx, stdout, databasePath(), args[0])
			},
		},
		{
			name:    "domain-binding remove",
			summary: "clear the panel domain binding from a console",
			usage:   "pbp domain-binding remove",
			run: func(ctx context.Context, _ []string) error {
				return removeDomainBinding(ctx, stdout, databasePath())
			},
		},
		{
			name:    "version",
			summary: "print the version and exit",
			usage:   "pbp version",
			noRoot:  true,
			run: func(context.Context, []string) error {
				_, err := fmt.Fprintln(stdout, version.Version)
				return err
			},
		},
	}
}
