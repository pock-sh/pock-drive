package main

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"os"
	"strings"
	"text/tabwriter"

	"github.com/pock-sh/pock-drive/api/internal/auth"
	"github.com/pock-sh/pock-drive/api/internal/config"
	"github.com/pock-sh/pock-drive/api/internal/core"
	"github.com/pock-sh/pock-drive/api/internal/db"
	"github.com/pock-sh/pock-drive/api/migrations"
)

func runAdmin(ctx context.Context, log *slog.Logger, args []string) error {
	if len(args) == 0 {
		return errors.New("usage: drive-api admin <create|set-password|set-role|enable|disable|list> [flags]")
	}
	driver := os.Getenv("DRIVE_DB")
	dbURL := os.Getenv("DRIVE_DATABASE_URL")
	if dbURL == "" && (driver == "" || driver == "sqlite") {
		dataDir := os.Getenv("DRIVE_DATA_DIR")
		if dataDir == "" {
			dataDir = "./data"
		}
		dbURL = "file:" + dataDir + "/pock-drive.db"
	}
	pool, err := db.Open(ctx, driver, dbURL)
	if err != nil {
		return err
	}
	defer pool.Close()
	if err := db.Migrate(ctx, pool, migrations.FS); err != nil {
		return err
	}
	svc := &core.Service{DB: pool, Log: log}

	sub, rest := args[0], args[1:]
	switch sub {
	case "create":
		fs := flag.NewFlagSet("admin create", flag.ContinueOnError)
		username := fs.String("username", "", "username (login identifier)")
		email := fs.String("email", "", "email address")
		name := fs.String("name", "", "display name")
		password := fs.String("password", "", "password (use - to read from stdin)")
		role := fs.String("role", "admin", "base role: admin | member | guest")
		if err := fs.Parse(rest); err != nil {
			return err
		}
		pw, err := readPasswordArg(*password)
		if err != nil {
			return err
		}
		hash, err := auth.HashPassword(pw)
		if err != nil {
			return err
		}
		u, err := svc.UpsertLocalUser(ctx, *username, *email, *name, *role, hash)
		if err != nil {
			return err
		}
		fmt.Printf("ok: id=%s username=%s email=%s role=%s\n", u.ID, u.Username, u.Email, u.BaseRole)
		return nil

	case "set-password":
		fs := flag.NewFlagSet("admin set-password", flag.ContinueOnError)
		user := fs.String("user", "", "username or email")
		password := fs.String("password", "", "new password (use - to read from stdin)")
		if err := fs.Parse(rest); err != nil {
			return err
		}
		if strings.TrimSpace(*user) == "" {
			return errors.New("--user is required")
		}
		pw, err := readPasswordArg(*password)
		if err != nil {
			return err
		}
		hash, err := auth.HashPassword(pw)
		if err != nil {
			return err
		}
		u, err := svc.UserByIdentifier(ctx, *user)
		if err != nil {
			return err
		}
		if err := svc.SetPasswordHash(ctx, u.ID, hash); err != nil {
			return err
		}
		fmt.Printf("password updated for %s (%s)\n", u.Username, u.Email)
		return nil

	case "set-role":
		fs := flag.NewFlagSet("admin set-role", flag.ContinueOnError)
		user := fs.String("user", "", "username or email")
		role := fs.String("role", "", "role: admin | member | guest")
		if err := fs.Parse(rest); err != nil {
			return err
		}
		u, err := svc.UserByIdentifier(ctx, *user)
		if err != nil {
			return err
		}
		u, err = svc.SetUserRoleDirect(ctx, u.ID, *role)
		if err != nil {
			return err
		}
		fmt.Printf("role updated: %s (%s) -> %s\n", u.Username, u.Email, u.BaseRole)
		return nil

	case "enable", "disable":
		fs := flag.NewFlagSet("admin "+sub, flag.ContinueOnError)
		user := fs.String("user", "", "username or email")
		if err := fs.Parse(rest); err != nil {
			return err
		}
		u, err := svc.UserByIdentifier(ctx, *user)
		if err != nil {
			return err
		}
		u, err = svc.SetUserDisabledDirect(ctx, u.ID, sub == "disable")
		if err != nil {
			return err
		}
		fmt.Printf("%sd: %s (%s)\n", sub, u.Username, u.Email)
		return nil

	case "list":
		us, err := svc.ListUsers(ctx, "")
		if err != nil {
			return err
		}
		tw := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
		fmt.Fprintln(tw, "ID\tUSERNAME\tEMAIL\tROLE\tSTATUS\tNAME")
		for _, u := range us {
			st := "active"
			if u.DisabledAt != nil {
				st = "disabled"
			}
			fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\n", u.ID, u.Username, u.Email, u.BaseRole, st, u.Name)
		}
		return tw.Flush()

	default:
		return fmt.Errorf("unknown admin subcommand %q (create | set-password | set-role | enable | disable | list)", sub)
	}
}

func readPasswordArg(raw string) (string, error) {
	if raw == "-" {
		r := bufio.NewReader(os.Stdin)
		line, err := r.ReadString('\n')
		if err != nil && !errors.Is(err, io.EOF) {
			return "", err
		}
		return strings.TrimRight(line, "\r\n"), nil
	}
	if raw == "" {
		return "", errors.New("--password is required (or pass --password - to read from stdin)")
	}
	return raw, nil
}

// bootstrapAdmin applies optional DRIVE_ADMIN_USERNAME / DRIVE_ADMIN_PASSWORD
// startup override so a fresh daemon or container always has an admin account.
func bootstrapAdmin(ctx context.Context, cfg config.Config, svc *core.Service, log *slog.Logger) error {
	if cfg.AdminPassword == "" || (cfg.AdminUsername == "" && cfg.AdminEmail == "") {
		return nil
	}
	hash, err := auth.HashPassword(cfg.AdminPassword)
	if err != nil {
		return fmt.Errorf("DRIVE_ADMIN_PASSWORD: %w", err)
	}
	u, err := svc.UpsertLocalUser(ctx, cfg.AdminUsername, cfg.AdminEmail, cfg.AdminUsername, "admin", hash)
	if err != nil {
		return fmt.Errorf("bootstrap admin user: %w", err)
	}
	log.Info("admin user bootstrapped", "username", u.Username, "email", u.Email)
	return nil
}
