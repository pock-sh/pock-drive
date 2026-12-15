package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"runtime"
	"strings"
	"syscall"
)

var (
	Version = "0.4.0"
	Commit  = "dev"
)

var (
	globalJSON    bool
	globalQuiet   bool
	globalNoColor bool
)

func cBold(s string) string {
	if globalNoColor {
		return s
	}
	return "\033[1m" + s + "\033[0m"
}
func cDim(s string) string {
	if globalNoColor {
		return s
	}
	return "\033[2m" + s + "\033[0m"
}
func cCyan(s string) string {
	if globalNoColor {
		return s
	}
	return "\033[36m" + s + "\033[0m"
}
func cGreen(s string) string {
	if globalNoColor {
		return s
	}
	return "\033[32m" + s + "\033[0m"
}
func cYellow(s string) string {
	if globalNoColor {
		return s
	}
	return "\033[33m" + s + "\033[0m"
}
func cRed(s string) string {
	if globalNoColor {
		return s
	}
	return "\033[31m" + s + "\033[0m"
}

func printJSON(v any) error {
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	return enc.Encode(v)
}

func usage() {
	fmt.Printf(`%s — Pock Drive CLI (%s)

%s
  pockd [global flags] <command> [args...]

%s
  login [url]              Sign in via Passkey/Touch ID, password, or token
  logout [profile]         Remove saved credentials for a server profile
  whoami                   Show active user and server profile
  servers [list|use|rm]    Manage multiple saved Pock Drive servers

%s
  ls [path|id]             List folder contents (--sort name|size|date, -a)
  tree [path|id]           Display folder hierarchy (--depth N)
  stat <path|id>           Show detailed file/folder metadata
  cat <path|id>            Stream file contents to stdout
  edit <path|id>           Open remote file in $EDITOR and auto-upload new version on save
  get <remote|url> [local] Resumable download (-r, --zip, --bwlimit, supports /s/ links)
  put <local> [remote|url] Resumable parallel upload (-r, -c N, --bwlimit, supports /s/ drops)
  sync <src> <dst>         Rsync-style folder sync (--dry-run, --delete, --watch, -c N)
  send <file>              Zero-auth P2P send (X-Wing PQ-E2EE, LAN direct + blind relay)
  receive <code>           Zero-auth P2P receive (resumable, SHA-256 verified)
  secret <send|recv|live>  Zero-disk E2EE P2P secret/key sharing (.env, SSH keys, --live sync)
  preview <file|path|id>   Render local or remote image inline (Kitty Graphics + half-block)
  open-uri <pockd://...>   Fetch & open a pockd://drop, pockd://rex, or Drive URI locally
  install-url-handler      Register macOS pockd:// URL scheme handler (click links in Rex)
  ui [path]                Interactive split-pane TUI (Kitty Graphics + CSI-u keyboard)
  mkdir <path>             Create folder (supports nested paths)
  mv <src> <dst>           Rename or move a file/folder
  rm <path|id>             Move to trash (--purge to permanently delete)
  open [path|id]           Open folder or file in your browser

%s
  search <query>           Hybrid search (--mode all|exact|ai, --limit N)
  ask [folder] <question>  Ask a folder/file a question using Drive's semantic passages
  share <path|id>          Create public share link (--slug, --password, --expires 7d, --copy)
  shares <path|id>         List or revoke share links (pockd shares revoke <id>)
  tag <path|id> <tags...>  Add tags to a file or folder
  grab <url> [folder]      Download web media via server yt-dlp plugin with live progress
  mount [--info|unmount]   Mount Drive natively (macOS Finder / Linux gio / Windows WebDAV)
  vault <init|put|get|cat> Client-side zero-knowledge POCKVLT v1 encrypted folders
  status                   Show server health, version, and Smart Auto-Update status
  update                   Update pockd CLI or server (--server, --auto on|off, --channel nightly)
  completion <zsh|bash|fish>  Print shell completion script
  version                  Show pockd version

%s
  -s, --server <url|name>  Target a specific server URL or saved profile
  -t, --token <token>      Override Bearer token (or set POCKD_TOKEN)
  --json                   Output machine-readable JSON
  -q, --quiet              Suppress progress bars
  --no-color               Disable ANSI colors
`,
		cBold(cGreen("pockd")), Version,
		cBold("Usage:"),
		cBold("Authentication & Servers:"),
		cBold("Files & Transfers:"),
		cBold("Search, Sharing & Server:"),
		cBold("Global Flags:"),
	)
}

func main() {
	if os.Getenv("NO_COLOR") != "" || runtime.GOOS == "windows" {
		globalNoColor = true
	}
	// Parse leading global flags
	var serverFlag, tokenFlag string
	rest := os.Args[1:]
	var filtered []string
	for i := 0; i < len(rest); i++ {
		a := rest[i]
		if len(filtered) == 0 {
			switch a {
			case "-s", "--server":
				if i+1 < len(rest) {
					i++
					serverFlag = rest[i]
					continue
				}
			case "-t", "--token":
				if i+1 < len(rest) {
					i++
					tokenFlag = rest[i]
					continue
				}
			case "--json":
				globalJSON = true
				continue
			case "-q", "--quiet":
				globalQuiet = true
				continue
			case "--no-color":
				globalNoColor = true
				continue
			case "-h", "--help":
				usage()
				return
			case "-v", "--version":
				fmt.Printf("pockd %s (%s, %s/%s)\n", Version, Commit, runtime.GOOS, runtime.GOARCH)
				return
			}
		} else {
			if a == "--json" {
				globalJSON = true
				continue
			}
			if a == "-q" || a == "--quiet" {
				globalQuiet = true
				continue
			}
			if a == "--no-color" {
				globalNoColor = true
				continue
			}
		}
		filtered = append(filtered, a)
	}

	if len(filtered) == 0 {
		usage()
		return
	}
	cmd := filtered[0]
	args := filtered[1:]

	// Allow `-h` / `--help` on any subcommand with zero login required
	for _, a := range args {
		if a == "-h" || a == "--help" {
			printCommandHelp(cmd)
			return
		}
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	// Restore default OS signal handling after the first Ctrl+C so a second Ctrl+C
	// always force-exits immediately even if an external call is blocked.
	go func() {
		<-ctx.Done()
		stop()
	}()

	var err error
	switch cmd {
	case "help":
		usage()
		return
	case "version":
		fmt.Printf("pockd %s (%s, %s/%s)\n", Version, Commit, runtime.GOOS, runtime.GOARCH)
		return
	case "completion":
		err = cmdCompletion(args)
	case "send", "drop":
		err = cmdSend(ctx, args)
	case "receive", "recv":
		err = cmdReceive(ctx, args)
	case "secret", "sec", "key":
		err = cmdSecret(ctx, args)
	case "open-uri":
		err = cmdOpenURI(ctx, args)
	case "install-url-handler":
		err = cmdInstallURLHandler(ctx, args)
	case "login":
		err = cmdLogin(ctx, args)
	case "logout":
		err = cmdLogout(args)
	case "servers", "server":
		err = cmdServers(args)
	case "update":
		cfg, _ := loadConfig()
		var profPtr *ServerProfile
		if p, pErr := resolveProfile(cfg, serverFlag, tokenFlag); pErr == nil {
			profPtr = &p
		}
		err = cmdUpdate(ctx, profPtr, args)
	default:
		// Allow zero-auth local file / directory / multi-image preview without login
		if cmd == "preview" || cmd == "img" || cmd == "view" {
			for i := 0; i < len(args); i++ {
				a := args[i]
				if a == "--cols" || a == "-w" || a == "--rows" || a == "-H" || a == "--protocol" || a == "--ratio" || a == "--block" || a == "-b" || a == "--grid" || a == "-g" || a == "--id" || a == "--title" {
					i++
					continue
				}
				if a == "--watch" {
					if i+1 < len(args) && !strings.HasPrefix(args[i+1], "-") {
						if _, derr := os.Stat(args[i+1]); derr != nil {
							i++ // duration arg like "1s"
						}
					}
					continue
				}
				if !strings.HasPrefix(a, "-") {
					if _, serr := os.Stat(a); serr == nil {
						err = cmdPreview(ctx, nil, args)
						goto done
					}
					break
				}
			}
		}
		// Allow zero-auth public /s/<token> share link download & upload without login
		if cmd == "get" || cmd == "pull" || cmd == "download" {
			hasPublic := false
			for _, a := range args {
				if _, _, ok := parsePublicShareURL(a); ok {
					hasPublic = true
					break
				}
			}
			if hasPublic {
				err = cmdGet(ctx, nil, args)
				break
			}
		}
		if cmd == "put" || cmd == "push" || cmd == "upload" {
			hasPublic := false
			for _, a := range args {
				if _, _, ok := parsePublicShareURL(a); ok {
					hasPublic = true
					break
				}
			}
			if hasPublic {
				err = cmdPut(ctx, nil, args)
				break
			}
		}
		cfg, cfgErr := loadConfig()
		if cfgErr != nil {
			err = cfgErr
			break
		}
		prof, pErr := resolveProfile(cfg, serverFlag, tokenFlag)
		if pErr != nil {
			err = pErr
			break
		}
		c := newClient(prof)
		switch cmd {
		case "whoami":
			err = cmdWhoami(ctx, c, prof)
		case "ls", "list":
			err = cmdLS(ctx, c, args)
		case "tree":
			err = cmdTree(ctx, c, args)
		case "stat", "info":
			err = cmdStat(ctx, c, args)
		case "mkdir":
			err = cmdMkdir(ctx, c, args)
		case "mv", "rename":
			err = cmdMV(ctx, c, args)
		case "rm", "delete":
			err = cmdRM(ctx, c, args)
		case "cat":
			err = cmdCat(ctx, c, args)
		case "edit", "ed":
			err = cmdEdit(ctx, c, args)
		case "get", "pull", "download":
			err = cmdGet(ctx, c, args)
		case "put", "push", "upload":
			err = cmdPut(ctx, c, args)
		case "sync":
			err = cmdSync(ctx, c, cfg, args)
		case "preview", "img", "view":
			err = cmdPreview(ctx, c, args)
		case "ui", "tui", "browse":
			err = cmdUI(ctx, c, cfg, prof, args)
		case "open":
			err = cmdOpen(ctx, c, args)
		case "search", "find":
			err = cmdSearch(ctx, c, args)
		case "ask", "qa":
			err = cmdAsk(ctx, c, args)
		case "share":
			err = cmdShare(ctx, c, args)
		case "shares":
			err = cmdShares(ctx, c, args)
		case "tag":
			err = cmdTag(ctx, c, args)
		case "grab", "dl":
			err = cmdGrab(ctx, c, args)
		case "mount":
			err = cmdMount(ctx, c, prof, args)
		case "vault":
			err = cmdVault(ctx, c, args)
		case "status":
			err = cmdStatus(ctx, c, prof)
		default:
			err = fmt.Errorf("unknown command %q (run `pockd --help`)", cmd)
		}
	}

done:
	if err != nil {
		if errors.Is(err, context.Canceled) {
			os.Exit(130)
		}
		if globalJSON {
			_ = printJSON(map[string]any{"ok": false, "error": err.Error()})
		} else {
			fmt.Fprintf(os.Stderr, "%s %s\n", cRed("error:"), err.Error())
		}
		os.Exit(1)
	}
}

func printCommandHelp(cmd string) {
	switch cmd {
	case "preview", "img", "view":
		fmt.Printf(`%s — Render a local image (zero login) or remote Drive file inline

%s
  pockd preview [flags] <local-file|drive-path|node-id>

%s
  --kitty             Force Kitty Graphics Protocol (APC G, f=100)
  --iterm2            Force iTerm2 Inline Images (OSC 1337)
  --blocks            Force truecolor Unicode half-block fallback
  --cols, -w N        Max width in terminal cells (default 56)
  --rows, -H N        Max height in terminal cells (default 24)
  --grid, -g N        Composite multiple images or a directory into an N-column grid
  --watch [1s]        Live-watch directory/files in alt-screen (zero-flicker updates)
  --in-place          Update terminal image in-place (Synchronized Output + Kitty ID)
  --rex               Open/reuse a right-hand Rex split pane (--focus=false)
  --ratio PCT         Rex split width percentage (default 42)
  --block, -b ID      Anchor Rex block ID (defaults to $REX_BLOCK)
`, cBold("pockd preview"), cBold("Usage:"), cBold("Flags:"))
	case "secret", "sec", "key":
		fmt.Printf(`%s — Zero-disk Post-Quantum E2EE P2P secret & key sharing (one-shot + live sync)

%s
  pockd secret send [--live] [--ttl 10m] [--keep-open] [--name label] [file|text|-]
  pockd secret live [file]                         Shortcut for send --live
  pockd secret recv [-o file] [--env] [--clip] [--raw] [--reveal] <code>

%s
  pockd secret send .env                           Burn-after-read .env drop (+ browser link)
  pockd secret live .env                           Live-sync edits to .env over E2EE P2P
  eval "$(pockd secret recv 742-amber-fox --env)"  Load keys directly into shell (zero disk)
  pockd secret recv 742-amber-fox --clip           Copy secret straight to clipboard
  pockd secret recv 742-amber-fox -o .env          Save with strict 0600 permissions
`, cBold("pockd secret"), cBold("Usage:"), cBold("Examples:"))
	case "open-uri":
		fmt.Printf(`%s — Fetch and open a pockd:// URI locally

%s
  pockd open-uri [--no-open] [--quicklook] [--inline] <pockd://...>

%s
  pockd://drop/<code>[?relay=...&lan=1]   Zero-auth P2P receive & open
  pockd://rex/<host>/<abs-path>           Pull via rex cp / scp & open
  pockd://file/<profile>/<path>           Download from Drive & open
`, cBold("pockd open-uri"), cBold("Usage:"), cBold("Supported URIs:"))
	default:
		usage()
	}
}

func cmdCompletion(args []string) error {
	sh := "zsh"
	if len(args) > 0 {
		sh = strings.ToLower(args[0])
	}
	cmds := "login logout whoami servers ls tree stat cat edit get put sync send receive secret preview open-uri install-url-handler ui mkdir mv rm open search ask share shares tag grab mount vault status update completion version help"
	switch sh {
	case "bash":
		fmt.Printf(`_pockd_complete() {
  local cur="${COMP_WORDS[COMP_CWORD]}"
  if [[ $COMP_CWORD -eq 1 ]]; then
    COMPREPLY=( $(compgen -W "%s" -- "$cur") )
  fi
}
complete -F _pockd_complete pockd
`, cmds)
	case "fish":
		for _, c := range strings.Fields(cmds) {
			fmt.Printf("complete -c pockd -f -n '__fish_use_subcommand' -a '%s'\n", c)
		}
	default:
		fmt.Printf(`#compdef pockd
_pockd() {
  local -a commands
  commands=(
    'login:Sign in via Passkey/Touch ID, password, or token'
    'logout:Remove saved credentials'
    'whoami:Show active user and server'
    'servers:Manage saved servers'
    'ls:List folder contents'
    'tree:Show folder hierarchy'
    'stat:Show file or folder metadata'
    'cat:Stream file to stdout'
    'edit:Edit remote file in $EDITOR and auto-upload on save'
    'get:Download file or folder'
    'put:Upload file or directory (resumable, parallel)'
    'sync:Rsync-style folder sync (--dry-run, --delete, --watch)'
    'send:Zero-auth P2P send (X-Wing PQ-E2EE)'
    'receive:Zero-auth P2P receive (resumable)'
    'secret:Zero-disk E2EE P2P secret & live key sharing'
    'preview:Render local or remote image inline (Kitty Graphics + half-block)'
    'open-uri:Fetch and open a pockd:// URI locally'
    'install-url-handler:Register macOS pockd:// URL scheme handler'
    'ui:Interactive split-pane TUI (Kitty Graphics + CSI-u keyboard)'
    'mkdir:Create folder'
    'mv:Rename or move item'
    'rm:Trash or delete item'
    'open:Open in browser'
    'search:Hybrid search'
    'ask:Ask a folder a question using semantic passages'
    'share:Create public share link'
    'shares:List or revoke share links'
    'tag:Add tags to a file or folder'
    'grab:Download web media via server plugin'
    'mount:Mount Drive natively via Finder / WebDAV'
    'vault:Client-side zero-knowledge POCKVLT v1 encrypted folders'
    'status:Show server health and auto-update status'
    'update:Update pockd CLI or server'
    'version:Show version'
  )
  _describe 'command' commands
}
compdef _pockd pockd
`)
	}
	return nil
}
