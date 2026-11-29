package core

import (
	"regexp"
	"strings"
)

// Client is what a User-Agent says about a visitor: browser, OS and kind of
// device, for the sharing activity view. Rough on purpose: enough to tell an
// auditor's Chrome on a Mac from a script.
type Client struct {
	Browser string `json:"browser"`
	Version string `json:"version,omitempty"`
	OS      string `json:"os"`
	Device  string `json:"device"` // desktop | mobile | tablet | bot | other
}

var (
	reEdge    = regexp.MustCompile(`Edg(?:e|A|iOS)?/(\d+)`)
	reOpera   = regexp.MustCompile(`(?:OPR|Opera)/(\d+)`)
	reSamsung = regexp.MustCompile(`SamsungBrowser/(\d+)`)
	reFirefox = regexp.MustCompile(`(?:Firefox|FxiOS)/(\d+)`)
	reChrome  = regexp.MustCompile(`(?:Chrome|CriOS)/(\d+)`)
	reSafari  = regexp.MustCompile(`Version/(\d+)(?:\.\d+)*.*Safari/`)
	reTool    = regexp.MustCompile(`^(curl|Wget|python-requests|Python-urllib|Go-http-client|okhttp|axios|node-fetch|undici|PostmanRuntime|libwww-perl|Java)[/ ]?([\d.]*)`)
	reBot     = regexp.MustCompile(`(?i)bot|crawler|spider|slurp|preview|facebookexternalhit|embedly|whatsapp|slack|discord|teams|skype`)
)

// ParseUserAgent reads a User-Agent header.
func ParseUserAgent(ua string) Client {
	ua = strings.TrimSpace(ua)
	c := Client{Browser: "Other", OS: "Other", Device: "desktop"}
	if ua == "" {
		return Client{Browser: "Unknown", OS: "Unknown", Device: "other"}
	}
	if m := reTool.FindStringSubmatch(ua); m != nil {
		return Client{Browser: m[1], Version: majorOf(m[2]), OS: "Other", Device: "bot"}
	}
	switch {
	case strings.Contains(ua, "iPad"):
		c.OS, c.Device = "iPadOS", "tablet"
	case strings.Contains(ua, "iPhone") || strings.Contains(ua, "iPod"):
		c.OS, c.Device = "iOS", "mobile"
	case strings.Contains(ua, "Android"):
		c.OS, c.Device = "Android", "mobile"
		if !strings.Contains(ua, "Mobile") {
			c.Device = "tablet"
		}
	case strings.Contains(ua, "Windows"):
		c.OS = "Windows"
	case strings.Contains(ua, "CrOS"):
		c.OS = "ChromeOS"
	case strings.Contains(ua, "Mac OS X") || strings.Contains(ua, "Macintosh"):
		c.OS = "macOS"
	case strings.Contains(ua, "Linux"):
		c.OS = "Linux"
	}
	for _, b := range []struct {
		name string
		re   *regexp.Regexp
	}{{"Edge", reEdge}, {"Opera", reOpera}, {"Samsung Internet", reSamsung}, {"Firefox", reFirefox}, {"Chrome", reChrome}, {"Safari", reSafari}} {
		if m := b.re.FindStringSubmatch(ua); m != nil {
			c.Browser, c.Version = b.name, m[1]
			break
		}
	}
	if reBot.MatchString(ua) {
		c.Device = "bot"
		if c.Browser == "Other" {
			c.Browser = botName(ua)
		}
	}
	return c
}

func majorOf(v string) string {
	if i := strings.IndexByte(v, '.'); i > 0 {
		return v[:i]
	}
	return v
}

// botName is the first product token of a crawler's User-Agent.
func botName(ua string) string {
	for _, f := range strings.FieldsFunc(ua, func(r rune) bool { return r == ' ' || r == ';' || r == '(' || r == ')' }) {
		if reBot.MatchString(f) {
			if i := strings.IndexByte(f, '/'); i > 0 {
				f = f[:i]
			}
			return f
		}
	}
	return "Bot"
}
