package sqlexec

import "encoding/json"

// The package's tests look at what a job produced through Reply's
// worker-side fields; the drive never decodes Out (reply.go), so only this
// test binary fills them back from it.
func init() { testDecode = decodeOut }

func decodeOut(job *Job, r *Reply) {
	if len(r.Out) == 0 {
		return
	}
	switch job.Kind {
	case "info":
		var v struct {
			Tables []Table `json:"tables"`
		}
		_ = json.Unmarshal(wrap(r.Out), &v)
		for i := range v.Tables {
			v.Tables[i].Counted = v.Tables[i].Rows != nil
		}
		r.Tables = v.Tables
	case "query", kindEnv, kindProbe:
		var v struct {
			Columns   []string        `json:"columns"`
			Rows      json.RawMessage `json:"rows"`
			Truncated bool            `json:"truncated"`
		}
		_ = json.Unmarshal(wrap(r.Out), &v)
		r.Columns, r.Rows, r.Truncated = v.Columns, v.Rows, v.Truncated
	case "rows":
		var g struct {
			Table      string          `json:"table"`
			Type       string          `json:"type"`
			Columns    []string        `json:"columns"`
			KeyColumns []string        `json:"key_columns"`
			Keys       json.RawMessage `json:"keys"`
			Rows       json.RawMessage `json:"rows"`
			Total      int64           `json:"total"`
			Truncated  bool            `json:"truncated"`
		}
		_ = json.Unmarshal(wrap(r.Out), &g)
		r.Grid = &Grid{Table: g.Table, Type: g.Type, Columns: g.Columns, KeyColumns: g.KeyColumns, Keys: g.Keys, Rows: g.Rows, Total: g.Total, Truncated: g.Truncated}
	case "write":
		var steps []struct {
			Columns         []string        `json:"columns"`
			Rows            json.RawMessage `json:"rows"`
			Truncated       bool            `json:"truncated"`
			Changes         int64           `json:"changes"`
			LastInsertRowID int64           `json:"last_insert_rowid"`
		}
		_ = json.Unmarshal(r.Out, &steps)
		for _, s := range steps {
			r.Steps = append(r.Steps, StepResult{Columns: s.Columns, Rows: s.Rows, Truncated: s.Truncated, Changes: s.Changes, LastInsertRowID: s.LastInsertRowID})
		}
	}
}

func wrap(members []byte) []byte {
	return append(append([]byte("{"), members...), '}')
}
