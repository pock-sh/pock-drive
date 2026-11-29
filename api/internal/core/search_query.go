package core

import (
	"path"
	"strings"
	"unicode"
)

var searchStopWords = map[string]bool{
	"a": true, "an": true, "and": true, "are": true, "as": true, "at": true,
	"be": true, "been": true, "but": true, "by": true, "do": true, "does": true,
	"for": true, "from": true, "had": true, "has": true, "have": true,
	"he": true, "her": true, "hers": true, "him": true, "his": true,
	"i": true, "if": true, "in": true, "into": true, "is": true, "it": true, "its": true,
	"me": true, "my": true, "no": true, "nor": true, "not": true,
	"of": true, "on": true, "or": true, "our": true, "ours": true,
	"she": true, "so": true, "than": true, "that": true, "the": true,
	"their": true, "them": true, "then": true, "there": true, "these": true,
	"they": true, "this": true, "those": true, "to": true, "too": true,
	"us": true, "was": true, "we": true, "were": true, "with": true,
	"you": true, "your": true, "yours": true,
}

func isSearchStopWord(w string) bool {
	return searchStopWords[strings.ToLower(w)]
}

type parsedSearchQuery struct {
	Raw          string
	CleanText    string   // text after stripping operators (ext:, type:, -exclude)
	FullPhrase   string   // normalized multi-word phrase (for phrase boost)
	Phrases      []string // explicit quoted phrases
	AllWords     []string // all positive words (lowercased, cleaned)
	ContentWords []string // non-stopword positive words (falls back to AllWords if all are stopwords)
	Excludes     []string // -word exclusions (lowercased)
	ExtFilter    string   // ext:mp3 -> ".mp3"
	TypeFilter   string   // type:audio|video|image|doc|code|folder|pdf|archive
}

func parseRichSearchQuery(raw string) parsedSearchQuery {
	out := parsedSearchQuery{Raw: strings.TrimSpace(raw)}
	s := out.Raw
	if s == "" {
		return out
	}

	// Tokenize respecting double quotes
	var tokens []string
	var cur strings.Builder
	inQuote := false
	for i := 0; i < len(s); i++ {
		ch := s[i]
		if ch == '"' {
			if inQuote {
				tok := strings.TrimSpace(cur.String())
				if tok != "" {
					tokens = append(tokens, `"`+tok+`"`)
				}
				cur.Reset()
				inQuote = false
			} else {
				if cur.Len() > 0 {
					tokens = append(tokens, cur.String())
					cur.Reset()
				}
				inQuote = true
			}
			continue
		}
		if !inQuote && (ch == ' ' || ch == '\t' || ch == '\n') {
			if cur.Len() > 0 {
				tokens = append(tokens, cur.String())
				cur.Reset()
			}
			continue
		}
		cur.WriteByte(ch)
	}
	if cur.Len() > 0 {
		tok := strings.TrimSpace(cur.String())
		if inQuote && tok != "" {
			tokens = append(tokens, `"`+tok+`"`)
		} else if tok != "" {
			tokens = append(tokens, tok)
		}
	}

	var cleanParts []string
	seenWord := map[string]bool{}
	for _, tok := range tokens {
		if strings.HasPrefix(tok, `"`) && strings.HasSuffix(tok, `"`) && len(tok) >= 2 {
			inner := strings.TrimSpace(strings.ToLower(tok[1 : len(tok)-1]))
			inner = strings.Join(strings.Fields(inner), " ")
			if inner != "" {
				out.Phrases = append(out.Phrases, inner)
				cleanParts = append(cleanParts, inner)
				for _, w := range strings.Fields(inner) {
					w = cleanQueryWord(w)
					if w != "" && !seenWord[w] {
						seenWord[w] = true
						out.AllWords = append(out.AllWords, w)
					}
				}
			}
			continue
		}
		low := strings.ToLower(tok)
		if strings.HasPrefix(low, "ext:") && len(low) > 4 {
			ext := strings.TrimPrefix(low[4:], ".")
			ext = cleanQueryWord(ext)
			if ext != "" {
				out.ExtFilter = "." + ext
			}
			continue
		}
		if strings.HasPrefix(low, "type:") && len(low) > 5 {
			out.TypeFilter = cleanQueryWord(low[5:])
			continue
		}
		if strings.HasPrefix(low, "-") && len(low) > 1 {
			ex := cleanQueryWord(low[1:])
			if ex != "" {
				out.Excludes = append(out.Excludes, ex)
			}
			continue
		}
		w := cleanQueryWord(low)
		if w != "" {
			cleanParts = append(cleanParts, w)
			if !seenWord[w] {
				seenWord[w] = true
				out.AllWords = append(out.AllWords, w)
			}
		}
	}

	out.CleanText = strings.Join(cleanParts, " ")
	if len(out.AllWords) >= 2 {
		out.FullPhrase = strings.Join(cleanParts, " ")
	}
	for _, w := range out.AllWords {
		if !isSearchStopWord(w) && len(w) >= 2 {
			out.ContentWords = append(out.ContentWords, w)
		}
	}
	if len(out.ContentWords) == 0 {
		out.ContentWords = append([]string(nil), out.AllWords...)
	}
	return out
}

func cleanQueryWord(w string) string {
	return strings.TrimFunc(strings.ToLower(w), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r) && r != '_' && r != '-'
	})
}

func (pq parsedSearchQuery) hasOperators() bool {
	return pq.ExtFilter != "" || pq.TypeFilter != "" || len(pq.Excludes) > 0
}

func (pq parsedSearchQuery) matchesFilters(name, rel, kind, mimeStr, content string) bool {
	if pq.ExtFilter != "" {
		if kind == "folder" || strings.ToLower(path.Ext(name)) != pq.ExtFilter {
			return false
		}
	}
	if pq.TypeFilter != "" {
		m := strings.ToLower(mimeStr)
		ext := strings.ToLower(strings.TrimPrefix(path.Ext(name), "."))
		switch pq.TypeFilter {
		case "folder", "dir":
			if kind != "folder" {
				return false
			}
		case "audio", "music", "song":
			if !strings.HasPrefix(m, "audio/") && ext != "mp3" && ext != "wav" && ext != "flac" && ext != "m4a" && ext != "ogg" && ext != "opus" {
				return false
			}
		case "video", "movie":
			if !strings.HasPrefix(m, "video/") && ext != "mp4" && ext != "mov" && ext != "mkv" && ext != "webm" {
				return false
			}
		case "image", "photo", "img":
			if !strings.HasPrefix(m, "image/") && ext != "jpg" && ext != "jpeg" && ext != "png" && ext != "webp" && ext != "gif" && ext != "heic" {
				return false
			}
		case "pdf":
			if m != "application/pdf" && ext != "pdf" {
				return false
			}
		case "doc", "docs", "text", "md", "markdown":
			if !strings.HasPrefix(m, "text/") && ext != "md" && ext != "txt" && ext != "pdf" && ext != "docx" && ext != "rtf" {
				return false
			}
		case "code":
			if ext != "go" && ext != "rs" && ext != "ts" && ext != "tsx" && ext != "js" && ext != "py" && ext != "c" && ext != "cpp" && ext != "h" && ext != "sh" && ext != "json" && ext != "yaml" && ext != "toml" {
				return false
			}
		case "archive", "zip":
			if ext != "zip" && ext != "tar" && ext != "gz" && ext != "7z" && ext != "rar" && ext != "dmg" {
				return false
			}
		}
	}
	if len(pq.Excludes) > 0 {
		ln := strings.ToLower(name)
		lr := strings.ToLower(rel)
		lc := strings.ToLower(content)
		for _, ex := range pq.Excludes {
			if containsWordBoundary(ln, ex) || containsWordBoundary(lr, ex) || containsWordBoundary(lc, ex) {
				return false
			}
		}
	}
	return true
}

func isWordByte(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || (b >= '0' && b <= '9')
}

// containsWordBoundary returns true when term appears in lowerHaystack at a word start boundary
// (and word end boundary for short <=3 char terms or phrases so "her" never matches "there"/"here",
// while allowing natural prefix/plural matches like "boat" -> "boats" for 4+ char terms).
func containsWordBoundary(lowerHaystack, lowerTerm string) bool {
	return findWordBoundaryIndex(lowerHaystack, lowerTerm) >= 0
}

func findWordBoundaryIndex(lowerHaystack, lowerTerm string) int {
	if lowerTerm == "" || len(lowerHaystack) < len(lowerTerm) {
		return -1
	}
	requireEnd := len(lowerTerm) <= 3 || strings.ContainsRune(lowerTerm, ' ')
	start := 0
	for {
		idx := strings.Index(lowerHaystack[start:], lowerTerm)
		if idx < 0 {
			return -1
		}
		abs := start + idx
		end := abs + len(lowerTerm)
		startOK := abs == 0 || !isWordByte(lowerHaystack[abs-1])
		endOK := !requireEnd || end == len(lowerHaystack) || !isWordByte(lowerHaystack[end])
		if startOK && endOK {
			return abs
		}
		start = abs + 1
		if start >= len(lowerHaystack) {
			return -1
		}
	}
}

// damerauLevenshtein computes edit distance (with transpositions) capped by maxDist+1.
func damerauLevenshtein(a, b string, maxDist int) int {
	la, lb := len(a), len(b)
	if la == 0 {
		return lb
	}
	if lb == 0 {
		return la
	}
	diff := la - lb
	if diff < 0 {
		diff = -diff
	}
	if diff > maxDist {
		return maxDist + 1
	}
	prev2 := make([]int, lb+1)
	prev := make([]int, lb+1)
	curr := make([]int, lb+1)
	for j := 0; j <= lb; j++ {
		prev[j] = j
	}
	for i := 1; i <= la; i++ {
		curr[0] = i
		rowMin := curr[0]
		for j := 1; j <= lb; j++ {
			cost := 1
			if a[i-1] == b[j-1] {
				cost = 0
			}
			v := prev[j] + 1
			if curr[j-1]+1 < v {
				v = curr[j-1] + 1
			}
			if prev[j-1]+cost < v {
				v = prev[j-1] + cost
			}
			if i > 1 && j > 1 && a[i-1] == b[j-2] && a[i-2] == b[j-1] {
				if prev2[j-2]+1 < v {
					v = prev2[j-2] + 1
				}
			}
			curr[j] = v
			if v < rowMin {
				rowMin = v
			}
		}
		if rowMin > maxDist {
			return maxDist + 1
		}
		prev2, prev, curr = prev, curr, prev2
	}
	return prev[lb]
}

// fuzzyMatchWords scores how well a text matches contentWords via typo-tolerant edit distance.
func fuzzyMatchWords(text string, contentWords []string) (int, float64) {
	if text == "" || len(contentWords) == 0 {
		return 0, 0
	}
	toks := strings.FieldsFunc(strings.ToLower(text), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r)
	})
	if len(toks) == 0 {
		return 0, 0
	}
	matched := 0
	var quality float64
	for _, qw := range contentWords {
		if len(qw) < 3 {
			continue
		}
		maxDist := 1
		if len(qw) >= 6 {
			maxDist = 2
		}
		best := maxDist + 1
		for _, t := range toks {
			if len(t) < 3 {
				continue
			}
			if t == qw || strings.HasPrefix(t, qw) {
				best = 0
				break
			}
			d := damerauLevenshtein(qw, t, maxDist)
			if d < best {
				best = d
			}
		}
		if best <= maxDist {
			matched++
			quality += 1.0 - float64(best)*0.3
		}
	}
	return matched, quality
}
