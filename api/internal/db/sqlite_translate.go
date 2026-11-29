package db

import (
	"fmt"
	"regexp"
	"strings"
)

var (
	rePGCast         = regexp.MustCompile(`::(?:character\s+varying|double\s+precision|timestamp\s+with(?:out)?\s+time\s+zone|time\s+with(?:out)?\s+time\s+zone|[a-zA-Z_][a-zA-Z0-9_]*)(?:\[\])*`)
	reForUpdate      = regexp.MustCompile(`(?i)\bFOR\s+(?:NO\s+KEY\s+)?(?:UPDATE|SHARE)(?:\s+OF\s+[a-zA-Z0-9_.,\s]+?)?(?:\s+(?:NOWAIT|SKIP\s+LOCKED))?\b`)
	reAnyParam       = regexp.MustCompile(`(?i)=\s*ANY\s*\(\s*(\$\d+|[a-zA-Z_][a-zA-Z0-9_.]*)\s*\)`)
	reNotAnyParam    = regexp.MustCompile(`(?i)<>\s*ALL\s*\(\s*(\$\d+)\s*\)`)
	reUnnestOrd      = regexp.MustCompile(`(?i)\bunnest\s*\(\s*(\$\d+)\s*\)\s+WITH\s+ORDINALITY\s+(?:AS\s+)?([a-zA-Z_][a-zA-Z0-9_]*)\s*\(\s*([a-zA-Z_][a-zA-Z0-9_]*)\s*,\s*([a-zA-Z_][a-zA-Z0-9_]*)\s*\)`)
	reTSVMatch       = regexp.MustCompile(`(?i)\b([a-zA-Z_][a-zA-Z0-9_]*)\.tsv(?:_en)?\s*@@\s*(websearch_to_tsquery\([^)]+\)|plainto_tsquery\([^)]+\)|\$\d+)`)
	reTSRankCD       = regexp.MustCompile(`(?i)\bts_rank_cd\s*\(\s*([a-zA-Z_][a-zA-Z0-9_]*)\.tsv(?:_en)?\s*,`)
	reUnnestParam    = regexp.MustCompile(`(?i)\bunnest\s*\(\s*(\$\d+)\s*\)`)
	reArrayAgg       = regexp.MustCompile(`(?i)\barray_agg\s*\(`)
	reIsDistinct     = regexp.MustCompile(`(?i)\bIS\s+DISTINCT\s+FROM\b`)
	reIsNotDistinct  = regexp.MustCompile(`(?i)\bIS\s+NOT\s+DISTINCT\s+FROM\b`)
	reIsTrue         = regexp.MustCompile(`(?i)\bIS\s+TRUE\b`)
	reIsFalse        = regexp.MustCompile(`(?i)\bIS\s+FALSE\b`)
	reIsNotTrue      = regexp.MustCompile(`(?i)\bIS\s+NOT\s+TRUE\b`)
	reILike          = regexp.MustCompile(`(?i)\bILIKE\b`)
	reNowInterval    = regexp.MustCompile(`(?i)\bnow\(\)\s*([+-])\s*(?:interval\s+'([^']+)'|(\$\d+)\s*\*\s*interval\s+'1\s+second')`)
	reIntervalLit    = regexp.MustCompile(`(?i)\binterval\s+'([^']+)'`)
	reCosineOp       = regexp.MustCompile(`(\$\d+|[a-zA-Z0-9_."]+)\s*<=>\s*(\$\d+|[a-zA-Z0-9_."]+)`)
	reExtractEpoch   = regexp.MustCompile(`(?i)EXTRACT\s*\(\s*EPOCH\s+FROM\s+([^)]+)\)`)
	reMakeInterval   = regexp.MustCompile(`(?i)make_interval\s*\(\s*secs\s*=>\s*([^)]+)\)`)
	rePGSeqLast      = regexp.MustCompile(`(?i)\bpg_sequence_last_value\s*\(\s*'events_seq_seq'\s*\)`)
	reStringAgg      = regexp.MustCompile(`(?i)\bstring_agg\s*\(`)
	reBoolLiteral    = regexp.MustCompile(`(?i)\b(true|false)\b`)
	reJSONHasKey     = regexp.MustCompile(`([a-zA-Z0-9_.$]+)\s+\?\s+('[^']+'|[a-zA-Z0-9_.$]+)`)
	reSelectFrom     = regexp.MustCompile(`(?i)\bSELECT\s+FROM\b`)
	reJSONBBuildObj  = regexp.MustCompile(`(?i)\bjsonb_build_object\s*\(`)
	reJSONBAgg       = regexp.MustCompile(`(?i)\bjsonb_agg\s*\(`)
	reJSONBStripNull = regexp.MustCompile(`(?i)\bjsonb_strip_nulls\s*\(`)
	reNowFunc        = regexp.MustCompile(`(?i)\bnow\(\)`)
	reDistinctOn     = regexp.MustCompile(`(?i)\bSELECT\s+DISTINCT\s+ON\s*\([^)]+\)\s*`)
	reRegexIMatch    = regexp.MustCompile(`([a-zA-Z0-9_.$]+)\s*~\*\s*('[^']+'|\$\d+)`)
	reRegexMatch     = regexp.MustCompile(`([a-zA-Z0-9_.$]+)\s*~\s*('[^']+'|\$\d+)`)
)

// expandFuncCall finds calls to name(arg1, arg2, ...) handling nested parens
// and replaces each call using repl(args).
func expandFuncCall(q, name string, repl func(args []string) string) string {
	lowerName := strings.ToLower(name)
	for {
		lq := strings.ToLower(q)
		idx := -1
		searchFrom := 0
		for {
			pos := strings.Index(lq[searchFrom:], lowerName+"(")
			if pos < 0 {
				break
			}
			abs := searchFrom + pos
			if abs > 0 {
				prev := lq[abs-1]
				if (prev >= 'a' && prev <= 'z') || (prev >= '0' && prev <= '9') || prev == '_' {
					searchFrom = abs + 1
					continue
				}
			}
			idx = abs
			break
		}
		if idx < 0 {
			return q
		}
		startArgs := idx + len(name) + 1
		depth := 1
		inStr := false
		var args []string
		argStart := startArgs
		end := -1
		for i := startArgs; i < len(q); i++ {
			c := q[i]
			if inStr {
				if c == '\'' {
					if i+1 < len(q) && q[i+1] == '\'' {
						i++
					} else {
						inStr = false
					}
				}
				continue
			}
			switch c {
			case '\'':
				inStr = true
			case '(':
				depth++
			case ')':
				depth--
				if depth == 0 {
					args = append(args, strings.TrimSpace(q[argStart:i]))
					end = i + 1
				}
			case ',':
				if depth == 1 {
					args = append(args, strings.TrimSpace(q[argStart:i]))
					argStart = i + 1
				}
			}
			if end >= 0 {
				break
			}
		}
		if end < 0 {
			return q
		}
		q = q[:idx] + repl(args) + q[end:]
	}
}


var (
	reFromTail   = regexp.MustCompile(`(?i)\bFROM\s+$`)
	reSelectTail = regexp.MustCompile(`(?i)\bSELECT\s+$`)
	reColAlias   = regexp.MustCompile(`(?i)^\s*(?:AS\s+)?([a-zA-Z_][a-zA-Z0-9_]*)\s*\(\s*([a-zA-Z_][a-zA-Z0-9_]*)\s*\)`)
	reSelAlias   = regexp.MustCompile(`(?i)^\s*(?:AS\s+)?([a-zA-Z_][a-zA-Z0-9_]*)`)
)

func expandDriveReadable(q string) string {
	const name = "drive_readable"
	for {
		lq := strings.ToLower(q)
		idx := -1
		searchFrom := 0
		for {
			pos := strings.Index(lq[searchFrom:], name+"(")
			if pos < 0 {
				break
			}
			abs := searchFrom + pos
			if abs > 0 {
				prev := lq[abs-1]
				if (prev >= 'a' && prev <= 'z') || (prev >= '0' && prev <= '9') || prev == '_' {
					searchFrom = abs + 1
					continue
				}
			}
			idx = abs
			break
		}
		if idx < 0 {
			return q
		}
		startArgs := idx + len(name) + 1
		depth := 1
		inStr := false
		var args []string
		argStart := startArgs
		end := -1
		for i := startArgs; i < len(q); i++ {
			c := q[i]
			if inStr {
				if c == '\'' {
					if i+1 < len(q) && q[i+1] == '\'' {
						i++
					} else {
						inStr = false
					}
				}
				continue
			}
			switch c {
			case '\'':
				inStr = true
			case '(':
				depth++
			case ')':
				depth--
				if depth == 0 {
					args = append(args, strings.TrimSpace(q[argStart:i]))
					end = i + 1
				}
			case ',':
				if depth == 1 {
					args = append(args, strings.TrimSpace(q[argStart:i]))
					argStart = i + 1
				}
			}
			if end >= 0 {
				break
			}
		}
		if end < 0 || len(args) != 4 {
			return q
		}
		u, st, adm, ids := args[0], args[1], args[2], strings.TrimSpace(args[3])
		upperIDs := strings.ToUpper(ids)
		var inClause string
		switch {
		case strings.HasPrefix(upperIDs, "ARRAY(") && strings.HasSuffix(ids, ")"):
			inClause = strings.TrimSpace(ids[6 : len(ids)-1])
		case strings.HasPrefix(upperIDs, "ARRAY[") && strings.HasSuffix(ids, "]"):
			inClause = strings.TrimSpace(ids[6 : len(ids)-1])
		default:
			inClause = "SELECT value FROM json_each(" + ids + ")"
		}
		prefix := q[:idx]
		suffix := q[end:]
		if reFromTail.MatchString(prefix) {
			colName := "id"
			aliasSuffix := ""
			if m := reColAlias.FindStringSubmatchIndex(suffix); m != nil {
				alias := suffix[m[2]:m[3]]
				colName = suffix[m[4]:m[5]]
				aliasSuffix = " AS " + alias
				suffix = suffix[m[1]:]
			}
			sub := fmt.Sprintf("(SELECT _drn.id AS %s FROM nodes _drn WHERE _drn.id IN (%s) AND drive_access_rank(%s, %s, %s, _drn.id) >= 1)%s",
				colName, inClause, u, st, adm, aliasSuffix)
			q = prefix + sub + suffix
		} else if reSelectTail.MatchString(prefix) {
			colAlias := ""
			if m := reSelAlias.FindStringSubmatchIndex(suffix); m != nil {
				kw := strings.ToUpper(suffix[m[2]:m[3]])
				// Do not consume SQL keywords that start the next clause
				if kw != "FROM" && kw != "WHERE" && kw != "ORDER" && kw != "LIMIT" && kw != "UNION" && kw != "EXCEPT" && kw != "INTERSECT" && kw != "GROUP" {
					colAlias = " AS " + suffix[m[2]:m[3]]
					suffix = suffix[m[1]:]
				}
			}
			sub := fmt.Sprintf("_drn.id%s FROM nodes _drn WHERE _drn.id IN (%s) AND drive_access_rank(%s, %s, %s, _drn.id) >= 1",
				colAlias, inClause, u, st, adm)
			q = prefix + sub + suffix
		} else {
			sub := fmt.Sprintf("(SELECT _drn.id FROM nodes _drn WHERE _drn.id IN (%s) AND drive_access_rank(%s, %s, %s, _drn.id) >= 1)",
				inClause, u, st, adm)
			q = prefix + sub + suffix
		}
	}
}

func expandDriveFunctions(q string) string {
	q = expandDriveReadable(q)
	q = expandFuncCall(q, "drive_child_gate", func(a []string) string {
		if len(a) != 1 {
			return "'open'"
		}
		return fmt.Sprintf("(SELECT CASE WHEN _n.trashed_at IS NOT NULL THEN 'trash' WHEN drive_sealed(%s) THEN 'sealed' ELSE 'open' END FROM nodes _n WHERE _n.id = %s)", a[0], a[0])
	})
	q = expandFuncCall(q, "drive_write_sealed", func(a []string) string {
		if len(a) != 2 {
			return "0"
		}
		return fmt.Sprintf("(SELECT CASE WHEN EXISTS (SELECT 1 FROM nodes WHERE id = %s) THEN drive_sealed(%s, %s) ELSE NULL END)", a[0], a[0], a[1])
	})
	q = expandFuncCall(q, "drive_sealed", func(a []string) string {
		if len(a) == 1 {
			return fmt.Sprintf("EXISTS (SELECT 1 FROM node_paths _sp JOIN nodes _sn ON _sn.id = _sp.ancestor_id WHERE _sp.descendant_id = %s AND _sn.sealed_at IS NOT NULL)", a[0])
		}
		if len(a) == 2 {
			return fmt.Sprintf("(EXISTS (SELECT 1 FROM node_paths _sp JOIN nodes _sn ON _sn.id = _sp.ancestor_id WHERE _sp.descendant_id = %s AND _sn.sealed_at IS NOT NULL) OR ((%s) = 1 AND EXISTS (SELECT 1 FROM nodes _sn JOIN node_paths _sp ON _sp.descendant_id = _sn.id WHERE _sp.ancestor_id = %s AND _sn.sealed_at IS NOT NULL)))", a[0], a[1], a[0])
		}
		return "0"
	})
	q = expandFuncCall(q, "drive_lock_branches", func(_ []string) string { return "1" })
	q = expandFuncCall(q, "drive_lasting_rank", func(a []string) string {
		if len(a) != 3 {
			return "0"
		}
		u, st, node := a[0], a[1], a[2]
		return fmt.Sprintf(`coalesce((SELECT max(drive_role_rank(_g.role)) FROM node_paths _np JOIN grants _g ON _g.node_id = _np.ancestor_id WHERE _np.descendant_id = %s AND _np.depth <= coalesce((SELECT min(_np2.depth) FROM node_paths _np2 JOIN nodes _n2 ON _n2.id = _np2.ancestor_id WHERE _np2.descendant_id = %s AND _n2.restricted = 1), 2147483647) AND _g.expires_at IS NULL AND ((_g.principal_type = 'user' AND _g.principal_id = %s) OR (_g.principal_type = 'all_staff' AND (%s) = 1) OR (_g.principal_type = 'group' AND _g.principal_id IN (SELECT group_id FROM group_members WHERE user_id = %s)))), 0)`,
			node, node, u, st, u)
	})
	q = expandFuncCall(q, "drive_fold", func(a []string) string {
		if len(a) != 1 {
			return "''"
		}
		return fmt.Sprintf("lower(%s)", a[0])
	})
	// Expand outer functions first since drive_access_rank calls drive_in_restricted & drive_grant_rank
	q = expandFuncCall(q, "drive_access_rank", func(a []string) string {
		if len(a) != 4 {
			return "0"
		}
		return fmt.Sprintf("(CASE WHEN (%s) = 1 AND NOT drive_in_restricted(%s) THEN 4 ELSE drive_grant_rank(%s, %s, %s) END)", a[2], a[3], a[0], a[1], a[3])
	})
	q = expandFuncCall(q, "drive_grant_rank", func(a []string) string {
		if len(a) != 3 {
			return "0"
		}
		u, st, node := a[0], a[1], a[2]
		return fmt.Sprintf(`coalesce((SELECT max(drive_role_rank(_g.role)) FROM node_paths _np JOIN grants _g ON _g.node_id = _np.ancestor_id WHERE _np.descendant_id = %s AND _np.depth <= coalesce((SELECT min(_np2.depth) FROM node_paths _np2 JOIN nodes _n2 ON _n2.id = _np2.ancestor_id WHERE _np2.descendant_id = %s AND _n2.restricted = 1), 2147483647) AND (_g.expires_at IS NULL OR _g.expires_at > strftime('%%Y-%%m-%%dT%%H:%%M:%%fZ','now')) AND ((_g.principal_type = 'user' AND _g.principal_id = %s) OR (_g.principal_type = 'all_staff' AND (%s) = 1) OR (_g.principal_type = 'group' AND _g.principal_id IN (SELECT group_id FROM group_members WHERE user_id = %s)))), 0)`,
			node, node, u, st, u)
	})
	q = expandFuncCall(q, "drive_in_restricted", func(a []string) string {
		if len(a) != 1 {
			return "0"
		}
		return fmt.Sprintf("EXISTS (SELECT 1 FROM node_paths _np JOIN nodes _n ON _n.id = _np.ancestor_id WHERE _np.descendant_id = %s AND _n.restricted = 1)", a[0])
	})
	q = expandFuncCall(q, "drive_held", func(a []string) string {
		if len(a) != 1 {
			return "0"
		}
		return fmt.Sprintf("EXISTS (SELECT 1 FROM node_paths _np JOIN legal_holds _lh ON _lh.node_id = _np.ancestor_id WHERE _np.descendant_id = %s AND _lh.released_at IS NULL)", a[0])
	})
	q = expandFuncCall(q, "drive_role_rank", func(a []string) string {
		if len(a) != 1 {
			return "0"
		}
		return fmt.Sprintf("(CASE %s WHEN 'viewer' THEN 1 WHEN 'contributor' THEN 2 WHEN 'editor' THEN 3 WHEN 'manager' THEN 4 ELSE 0 END)", a[0])
	})
	return q
}

// translateSQLite rewrites Postgres-flavored SQL into SQLite/libSQL-compatible SQL
// while preserving quoted string literals verbatim.

var reNowMakePrefix = regexp.MustCompile(`(?i)\bnow\(\)\s*([+-])\s*make_interval\s*\(\s*(mins|days|secs)\s*=>`)

func expandNowMakeInterval(q string) string {
	for {
		loc := reNowMakePrefix.FindStringSubmatchIndex(q)
		if loc == nil {
			return q
		}
		sign := q[loc[2]:loc[3]]
		unit := strings.ToLower(q[loc[4]:loc[5]])
		sqlUnit := "seconds"
		switch unit {
		case "mins":
			sqlUnit = "minutes"
		case "days":
			sqlUnit = "days"
		}
		startExpr := loc[1]
		depth := 1
		inStr := false
		end := -1
		for i := startExpr; i < len(q); i++ {
			c := q[i]
			if inStr {
				if c == '\'' {
					if i+1 < len(q) && q[i+1] == '\'' {
						i++
					} else {
						inStr = false
					}
				}
				continue
			}
			switch c {
			case '\'':
				inStr = true
			case '(':
				depth++
			case ')':
				depth--
				if depth == 0 {
					end = i + 1
				}
			}
			if end >= 0 {
				break
			}
		}
		if end < 0 {
			return q
		}
		expr := strings.TrimSpace(q[startExpr : end-1])
		repl := fmt.Sprintf("strftime('%%Y-%%m-%%dT%%H:%%M:%%fZ', 'now', printf('%s%%d %s', %s))", sign, sqlUnit, expr)
		q = q[:loc[0]] + repl + q[end:]
	}
}

func translateSQLite(q string) string {
	// Expand PG helper functions into portable SQLite/libSQL expressions first.
	q = expandDriveFunctions(q)

	q = rePGSeqLast.ReplaceAllString(q, "(SELECT coalesce(max(seq), 0) FROM events)")
	q = expandNowMakeInterval(q)
	full := reNowInterval.ReplaceAllStringFunc(q, func(m string) string {
		sub := reNowInterval.FindStringSubmatch(m)
		sign := sub[1]
		if sub[2] != "" {
			return "strftime('%Y-%m-%dT%H:%M:%fZ', 'now', '" + sign + sub[2] + "')"
		}
		return "strftime('%Y-%m-%dT%H:%M:%fZ', 'now', printf('%s%f seconds', '" + sign + "', " + sub[3] + "))"
	})
	if full != q {
		q = full
	}
	q = reJSONHasKey.ReplaceAllString(q, "json_has_key($1, $2)")
	q = reRegexIMatch.ReplaceAllString(q, "regexp_imatch($1, $2)")
	q = reRegexMatch.ReplaceAllString(q, "regexp_match($1, $2)")
	q = reDistinctOn.ReplaceAllString(q, "SELECT ")

	type seg struct {
		text string
		lit  bool
	}
	var segs []seg
	var cur strings.Builder
	inLit := false
	for i := 0; i < len(q); i++ {
		c := q[i]
		if inLit {
			cur.WriteByte(c)
			if c == '\'' {
				if i+1 < len(q) && q[i+1] == '\'' {
					cur.WriteByte(q[i+1])
					i++
				} else {
					segs = append(segs, seg{text: cur.String(), lit: true})
					cur.Reset()
					inLit = false
				}
			}
		} else {
			if c == '-' && i+1 < len(q) && q[i+1] == '-' {
				// Skip SQL line comment so apostrophes inside comments never start a string literal
				for i < len(q) && q[i] != '\n' {
					i++
				}
				cur.WriteByte('\n')
				continue
			}
			if c == '\'' {
				if cur.Len() > 0 {
					segs = append(segs, seg{text: cur.String(), lit: false})
					cur.Reset()
				}
				cur.WriteByte(c)
				inLit = true
			} else {
				cur.WriteByte(c)
			}
		}
	}
	if cur.Len() > 0 {
		segs = append(segs, seg{text: cur.String(), lit: inLit})
	}

	var out strings.Builder
	for i, s := range segs {
		if s.lit {
			if s.text == "'{}'" && i > 0 && strings.Contains(strings.ToLower(segs[i-1].text), "array_agg") {
				out.WriteString("'[]'")
			} else {
				out.WriteString(s.text)
			}
			continue
		}
		t := s.text
		t = rePGCast.ReplaceAllString(t, "")
		t = reForUpdate.ReplaceAllString(t, "")
		t = reSelectFrom.ReplaceAllString(t, "SELECT 1 FROM")
		t = reJSONBBuildObj.ReplaceAllString(t, "json_object(")
		t = reJSONBAgg.ReplaceAllString(t, "json_group_array(")
		t = reJSONBStripNull.ReplaceAllString(t, "(")
		t = reNowFunc.ReplaceAllString(t, "strftime('%Y-%m-%dT%H:%M:%fZ','now')")
		t = reAnyParam.ReplaceAllString(t, " IN (SELECT value FROM json_each($1))")
		t = reNotAnyParam.ReplaceAllString(t, " NOT IN (SELECT value FROM json_each($1))")
		t = reUnnestOrd.ReplaceAllString(t, "(SELECT value AS $3, (key + 1) AS $4 FROM json_each($1)) AS $2")
		t = reUnnestParam.ReplaceAllString(t, "(SELECT value FROM json_each($1))")
		t = reArrayAgg.ReplaceAllString(t, "json_group_array(")
		t = reStringAgg.ReplaceAllString(t, "group_concat(")
		t = reIsNotDistinct.ReplaceAllString(t, "IS")
		t = reIsDistinct.ReplaceAllString(t, "IS NOT")
		t = reIsNotTrue.ReplaceAllString(t, "!= 1")
		t = reIsTrue.ReplaceAllString(t, "= 1")
		t = reIsFalse.ReplaceAllString(t, "= 0")
		t = reILike.ReplaceAllString(t, "LIKE")
		t = reCosineOp.ReplaceAllString(t, "cos_dist($1, $2)")
		t = reExtractEpoch.ReplaceAllString(t, "((julianday($1) - 2440587.5) * 86400.0)")
		t = reMakeInterval.ReplaceAllString(t, "($1)")
		t = reBoolLiteral.ReplaceAllStringFunc(t, func(m string) string {
			if strings.EqualFold(m, "true") {
				return "1"
			}
			return "0"
		})
		out.WriteString(t)
	}
	res := out.String()
	res = reTSVMatch.ReplaceAllString(res, "ts_match(coalesce($1.tsv, $1.content), $2)")
	res = reTSRankCD.ReplaceAllString(res, "ts_rank_cd(coalesce($1.tsv, $1.content),")
	res = reIntervalLit.ReplaceAllString(res, "'$1'")
	return res
}
