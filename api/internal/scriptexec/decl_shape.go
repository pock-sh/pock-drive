package scriptexec

// The declaration's shape (review of #139, item 1). A run rebuilds the
// declaration from the source and calls the function it finds under its
// entry; the drive checked who may run it against the declaration stored
// when the version was read. The shape is that declaration with each
// function named by its place in the source (its prototype's index in the
// chunk, and the values it closes over), hashed: two readings with the same
// shape put the same code under the same names, with the same rules. The
// drive stores it with the declaration and sends it with every run; a
// worker whose reading has another shape runs nothing (CodeDeclChanged).

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"hash"
	"sort"

	lua "github.com/yuin/gopher-lua"
)

// maxShapeDepth bounds the walk (a table that holds itself is named once).
const maxShapeDepth = 64

func (v *vm) shape() (string, error) {
	if v.decl == nil || v.main == nil {
		return "", errors.New("no declaration")
	}
	ids := map[*lua.FunctionProto]int{}
	var number func(p *lua.FunctionProto)
	number = func(p *lua.FunctionProto) {
		ids[p] = len(ids)
		for _, c := range p.FunctionPrototypes {
			number(c)
		}
	}
	number(v.main)
	w := &shapeWriter{h: sha256.New(), ids: ids, seen: map[lua.LValue]int{}}
	if err := w.write(v.decl, 0); err != nil {
		return "", err
	}
	return hex.EncodeToString(w.h.Sum(nil)), nil
}

type shapeWriter struct {
	h    hash.Hash
	ids  map[*lua.FunctionProto]int
	seen map[lua.LValue]int
}

func (w *shapeWriter) write(x lua.LValue, depth int) error {
	if depth > maxShapeDepth {
		return errors.New("the declaration is nested too deeply")
	}
	switch y := x.(type) {
	case *lua.LNilType:
		fmt.Fprint(w.h, "nil;")
	case lua.LBool:
		fmt.Fprintf(w.h, "b%t;", bool(y))
	case lua.LNumber:
		fmt.Fprintf(w.h, "n%v;", float64(y))
	case lua.LString:
		fmt.Fprintf(w.h, "s%q;", string(y))
	case *lua.LTable:
		if n, ok := w.seen[y]; ok {
			fmt.Fprintf(w.h, "@%d;", n)
			return nil
		}
		w.seen[y] = len(w.seen)
		// Keys in a fixed order (strings, then numbers, then the rest by
		// type), whatever order they were set in.
		type kv struct {
			key string
			k   lua.LValue
			v   lua.LValue
		}
		var kvs []kv
		y.ForEach(func(k, val lua.LValue) {
			var key string
			switch kk := k.(type) {
			case lua.LString:
				key = "s" + string(kk)
			case lua.LNumber:
				key = fmt.Sprintf("n%020.6f", float64(kk))
			default:
				key = "t" + k.Type().String()
			}
			kvs = append(kvs, kv{key, k, val})
		})
		sort.SliceStable(kvs, func(i, j int) bool { return kvs[i].key < kvs[j].key })
		fmt.Fprint(w.h, "{")
		for _, e := range kvs {
			if err := w.write(e.k, depth+1); err != nil {
				return err
			}
			if err := w.write(e.v, depth+1); err != nil {
				return err
			}
		}
		fmt.Fprint(w.h, "}")
	case *lua.LFunction:
		if n, ok := w.seen[y]; ok {
			fmt.Fprintf(w.h, "@%d;", n)
			return nil
		}
		w.seen[y] = len(w.seen)
		if y.IsG || y.Proto == nil {
			fmt.Fprint(w.h, "g;") // a host function: the same in every worker
			return nil
		}
		id, ok := w.ids[y.Proto]
		if !ok {
			return errors.New("a function in the declaration is not from this script")
		}
		fmt.Fprintf(w.h, "f%d(", id)
		for _, uv := range y.Upvalues {
			if err := w.write(uv.Value(), depth+1); err != nil {
				return err
			}
		}
		fmt.Fprint(w.h, ")")
	default:
		fmt.Fprintf(w.h, "%s;", x.Type().String())
	}
	return nil
}
