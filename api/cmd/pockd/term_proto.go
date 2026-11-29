package main

import (
	"encoding/base64"
	"fmt"
	"os"
	"strings"
)

// Modern Terminal Protocols (Ghostty, Kitty, WezTerm, iTerm2, Windows Terminal, VS Code):
// - CSI ? 2026 h/l : Synchronized Output (tear-free redraws)
// - OSC 8          : Clickable hyperlinks
// - OSC 9;4        : Native tab / Dock progress bar
// - OSC 777 / 9    : Native desktop completion notifications
// - OSC 52         : SSH-safe clipboard copy
// - tmux DCS       : Transparent escape passthrough inside tmux

const (
	syncUpdateBegin = "\033[?2026h"
	syncUpdateEnd   = "\033[?2026l"

	mouseEnableSeq  = "\033[?1000h\033[?1006h"
	mouseDisableSeq = "\033[?1006l\033[?1000l"

	bracketPasteEnable  = "\033[?2004h"
	bracketPasteDisable = "\033[?2004l"
)

func inTmux() bool {
	return os.Getenv("TMUX") != ""
}

// wrapTmuxPassthrough wraps an escape sequence in tmux DCS passthrough when inside tmux.
func wrapTmuxPassthrough(seq string) string {
	if !inTmux() {
		return seq
	}
	return "\033Ptmux;" + strings.ReplaceAll(seq, "\033", "\033\033") + "\033\\"
}

// osc8Link wraps visible label text in a clickable OSC 8 terminal hyperlink when writing to a TTY.
func osc8Link(targetURL, label string) string {
	if globalNoColor || globalJSON || targetURL == "" || !isTTY(os.Stdout) {
		return label
	}
	return "\033]8;;" + targetURL + "\033\\" + label + "\033]8;;\033\\"
}

// emitOSC94Progress emits native tab/Dock progress (state: 0=clear, 1=normal, 2=error, 3=indeterminate).
func emitOSC94Progress(state, pct int) {
	if globalQuiet || globalJSON || globalNoColor || !isTTY(os.Stderr) {
		return
	}
	if pct < 0 {
		pct = 0
	}
	if pct > 100 {
		pct = 100
	}
	var seq string
	if state == 0 {
		seq = "\033]9;4;0\033\\"
	} else {
		seq = fmt.Sprintf("\033]9;4;%d;%d\033\\", state, pct)
	}
	fmt.Fprint(os.Stderr, wrapTmuxPassthrough(seq))
}

// emitDesktopNotify sends a native terminal notification (OSC 777 on Ghostty/Kitty/WezTerm/Foot, OSC 9 on iTerm2/WT).
func emitDesktopNotify(title, body string) {
	if globalQuiet || globalJSON || globalNoColor || !isTTY(os.Stderr) {
		return
	}
	if strings.EqualFold(os.Getenv("POCKD_NOTIFY"), "0") || strings.EqualFold(os.Getenv("POCKD_NOTIFY"), "off") {
		return
	}
	clean := func(s string) string {
		s = strings.ReplaceAll(s, "\033", "")
		s = strings.ReplaceAll(s, "\a", "")
		s = strings.ReplaceAll(s, ";", " ")
		return strings.TrimSpace(s)
	}
	title, body = clean(title), clean(body)
	prog := strings.ToLower(os.Getenv("TERM_PROGRAM"))
	var seq string
	if prog == "iterm.app" || os.Getenv("WT_SESSION") != "" {
		seq = fmt.Sprintf("\033]9;%s: %s\a", title, body)
	} else {
		seq = fmt.Sprintf("\033]777;notify;%s;%s\033\\", title, body)
	}
	fmt.Fprint(os.Stderr, wrapTmuxPassthrough(seq))
}

// emitOSC52Clipboard writes text to the local terminal clipboard — works even over SSH!
func emitOSC52Clipboard(text string) {
	if text == "" || !isTTY(os.Stderr) {
		return
	}
	b64 := base64.StdEncoding.EncodeToString([]byte(text))
	seq := "\033]52;c;" + b64 + "\a"
	fmt.Fprint(os.Stderr, wrapTmuxPassthrough(seq))
}
