package mcpserver

import (
	"context"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/pock-sh/pock-drive/api/internal/core"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// docs/guide-mcp.md is where people and agents learn the drive's MCP tools
// (rendered at /docs/mcp, raw at /docs/raw/guide-mcp.md). Every tool the server
// offers must be in its "Tools" section, and that section must name no tool
// the server doesn't offer. The databases and notifications features are
// switched on so their tools (hidden while DRIVE_DATABASES or
// DRIVE_NOTIFICATIONS is off) are counted too.
func TestEveryToolIsDocumented(t *testing.T) {
	srv := mcp.NewServer(&mcp.Implementation{Name: "pock-drive", Version: "1"}, nil)
	(&tools{s: &core.Service{Databases: &core.Databases{}, Scripts: &core.Scripts{}, Notifications: true}}).register(srv) // scripts and notifications on too
	ct, st := mcp.NewInMemoryTransports()
	ctx := context.Background()
	if _, err := srv.Connect(ctx, st, nil); err != nil {
		t.Fatal(err)
	}
	sess, err := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "1"}, nil).Connect(ctx, ct, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()
	list, err := sess.ListTools(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, tool := range list.Tools {
		names = append(names, tool.Name)
		if len(tool.Description) < 40 {
			t.Errorf("%s: a description this short doesn't tell a model when to use it: %q", tool.Name, tool.Description)
		}
	}
	checkToolDocs(t, filepath.Join("..", "..", "..", "docs", "guide-mcp.md"), names)
}

var toolRow = regexp.MustCompile("^\\|\\s*`([a-z_]+)`\\s*\\|")

// checkToolDocs fails unless the "## Tools" section of the doc has a table
// row (| `name` | …) for each tool and none for a tool that doesn't exist.
func checkToolDocs(t *testing.T, doc string, tools []string) {
	t.Helper()
	b, err := os.ReadFile(doc)
	if err != nil {
		t.Fatal(err)
	}
	documented := map[string]bool{}
	in := false
	for _, line := range strings.Split(string(b), "\n") {
		if strings.HasPrefix(line, "## ") {
			in = strings.TrimSpace(line) == "## Tools"
			continue
		}
		if m := toolRow.FindStringSubmatch(line); in && m != nil {
			documented[m[1]] = true
		}
	}
	if len(documented) == 0 {
		t.Fatalf("%s has no \"## Tools\" section with a row per tool", doc)
	}
	offered := map[string]bool{}
	for _, name := range tools {
		offered[name] = true
		if !documented[name] {
			t.Errorf("%s: tool %q has no row in its Tools table", filepath.Base(doc), name)
		}
	}
	for name := range documented {
		if !offered[name] {
			t.Errorf("%s: documents tool %q, which the server doesn't offer", filepath.Base(doc), name)
		}
	}
}
