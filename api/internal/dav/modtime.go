package dav

import (
	"bytes"
	"context"
	"encoding/xml"
	"io"
	"math"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/pock-sh/pock-drive/api/internal/core"
)

// Client modified times over WebDAV (core/modtime.go). What clients send:
//   - Windows' mini-redirector: PROPPATCH Z:Win32LastModifiedTime
//     (urn:schemas-microsoft-com:), an HTTP date, after each save.
//   - Sync tools speaking the ownCloud/Nextcloud dialect (rclone, the
//     Nextcloud and ownCloud clients, some macOS tools): an X-OC-Mtime header
//     on PUT, Unix seconds, answered with X-OC-MTime: accepted.
//   - Some clients PROPPATCH DAV:getlastmodified.
// Finder sets no modified time over WebDAV. All of these have whole-second
// precision; PROPFIND's getlastmodified (an HTTP date) has too.
//
// A time that can't be kept (out of range, or the caller may not edit the
// item) is dropped silently: these requests answered success before the
// drive kept times, and a client must not start failing saves over a date.

const msNS = "urn:schemas-microsoft-com:"

// ocMtime reads X-OC-Mtime: Unix seconds, maybe with a fraction.
func ocMtime(r *http.Request) (time.Time, bool) {
	v := strings.TrimSpace(r.Header.Get("X-OC-Mtime"))
	if v == "" {
		return time.Time{}, false
	}
	f, err := strconv.ParseFloat(v, 64)
	if err != nil || math.IsNaN(f) || math.IsInf(f, 0) {
		return time.Time{}, false
	}
	sec, frac := math.Modf(f)
	return time.Unix(int64(sec), int64(math.Round(frac*1000))*int64(time.Millisecond)).UTC(), true
}

// keepModTime sets a node's modified time, reporting whether it was kept.
func (h *Handler) keepModTime(ctx context.Context, a core.Actor, id uuid.UUID, t time.Time) bool {
	mt := core.ModTimeAt(t)
	if _, err := mt.Resolve(); err != nil {
		return false
	}
	if _, err := h.S.Update(ctx, a, id, core.UpdateIn{ModifiedAt: mt}); err != nil {
		if h.Log != nil {
			h.Log.Debug("dav: modified time not kept", "err", err)
		}
		return false
	}
	return true
}

// proppatchValues is a PROPPATCH body with the values set.
type proppatchValues struct {
	Set []struct {
		Prop struct {
			Any []struct {
				XMLName xml.Name
				Value   string `xml:",chardata"`
			} `xml:",any"`
		} `xml:"DAV: prop"`
	} `xml:"DAV: set"`
}

// proppatchModTime finds a modified time in a PROPPATCH body (and leaves the
// body readable again for the reply).
func proppatchModTime(r *http.Request) (time.Time, bool) {
	b, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	r.Body = io.NopCloser(bytes.NewReader(b))
	if err != nil {
		return time.Time{}, false
	}
	var v proppatchValues
	if xml.Unmarshal(b, &v) != nil {
		return time.Time{}, false
	}
	for _, s := range v.Set {
		for _, p := range s.Prop.Any {
			if (p.XMLName.Space == msNS && p.XMLName.Local == "Win32LastModifiedTime") ||
				(p.XMLName.Space == davNS && p.XMLName.Local == "getlastmodified") {
				if t, err := http.ParseTime(strings.TrimSpace(p.Value)); err == nil {
					return t.UTC(), true
				}
			}
		}
	}
	return time.Time{}, false
}
