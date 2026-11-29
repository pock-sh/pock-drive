package transform

import (
	"fmt"
	"path"
	"sort"
	"strings"
)

type File struct {
	Rel, VersionID string
	Size           int64
	Mime           string
}

// MatchInputs matches relative file paths case-insensitively and preserves their spelling.
func MatchInputs(g Graph, files []File) (map[string][]File, []Problem) {
	matched := make(map[string][]File, len(g.Inputs))
	var problems []Problem
	for _, name := range sortedKeys(g.Inputs) {
		spec := g.Inputs[name]
		segments, err := selectorSegments(spec.Match, true)
		if err != nil {
			problems = append(problems, Problem{"inputs." + name + ".match", err.Error()})
			continue
		}
		matched[name] = []File{}
		for _, f := range files {
			if matchSegments(segments, f.Rel) {
				matched[name] = append(matched[name], f)
			}
		}
		sortFiles(matched[name])
		problems = append(problems, inputCount(name, spec, len(matched[name]))...)
	}
	return matched, problems
}

func sortFiles(files []File) {
	sort.Slice(files, func(i, j int) bool {
		if files[i].Rel != files[j].Rel {
			return files[i].Rel < files[j].Rel
		}
		return files[i].VersionID < files[j].VersionID
	})
}

func inputCount(name string, spec InputSpec, count int) []Problem {
	p := "inputs." + name
	if spec.Min < 0 || spec.Max != nil && (*spec.Max < 0 || *spec.Max < spec.Min) {
		return []Problem{{p, "invalid min/max bounds"}}
	}
	if count < spec.Min {
		return []Problem{{p, fmt.Sprintf("matched %d files, minimum is %d", count, spec.Min)}}
	}
	if spec.Max != nil && count > *spec.Max {
		return []Problem{{p, fmt.Sprintf("matched %d files, maximum is %d", count, *spec.Max)}}
	}
	return nil
}

// templateVars validates syntax separately from expansion so file names cannot
// inject additional template variables. ext excludes the leading dot.
func templateVars(p string) ([]string, error) {
	if p == "*" {
		return nil, nil
	}
	if !safeRelative(p) || strings.ContainsAny(p, "*?[]") {
		return nil, fmt.Errorf("invalid output path")
	}
	var vars []string
	for rest := p; rest != ""; {
		i := strings.IndexAny(rest, "{}")
		if i < 0 {
			break
		}
		if rest[i] != '{' {
			return nil, fmt.Errorf("unmatched template brace")
		}
		end := strings.IndexByte(rest[i:], '}')
		if end < 0 {
			return nil, fmt.Errorf("unmatched template brace")
		}
		variable := rest[i+1 : i+end]
		dot := strings.LastIndexByte(variable, '.')
		if dot < 1 || strings.ContainsAny(variable, "{}/") {
			return nil, fmt.Errorf("invalid template variable %q", variable)
		}
		switch variable[dot+1:] {
		case "stem", "name", "ext":
		default:
			return nil, fmt.Errorf("unknown template variable %q", variable)
		}
		vars = append(vars, variable[:dot])
		rest = rest[i+end+1:]
	}
	return vars, nil
}

func expandOutput(template, input, rel string) (string, error) {
	name := path.Base(rel)
	ext := path.Ext(name)
	replacer := strings.NewReplacer(
		"{"+input+".name}", name,
		"{"+input+".stem}", strings.TrimSuffix(name, ext),
		"{"+input+".ext}", strings.TrimPrefix(ext, "."),
	)
	expanded := replacer.Replace(template)
	if expanded != "*" && !safeRelative(expanded) {
		return "", fmt.Errorf("invalid expanded output path %q", expanded)
	}
	return expanded, nil
}

// outputPaths records files (true) and their containing folders (false).
type outputPaths map[string]bool

func (paths outputPaths) add(name string) error {
	if file, exists := paths[name]; exists {
		if file {
			return fmt.Errorf("duplicate output path %q", name)
		}
		return fmt.Errorf("output path %q is both a file and a folder", name)
	}
	for i, c := range name {
		if c == '/' {
			parent := name[:i]
			if paths[parent] {
				return fmt.Errorf("output path %q is both a file and a folder", parent)
			}
			paths[parent] = false
		}
	}
	paths[name] = true
	return nil
}
