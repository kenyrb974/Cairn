package dbcopy

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"
)

// DumpHead starts each file of a dump: the files may be read one by one.
const DumpHead = "SET NAMES utf8mb4;\nSET time_zone='+00:00';\nSET foreign_key_checks=0;\nSET unique_checks=0;\nSET sql_mode='" + plainMode + "';\n"

// Dump writes db as SQL for the mysql program, as it is at one moment. It
// starts without DumpHead. After each statement, cut may put the end of w in
// another file. No comment is written: a name in one could give orders to the
// program that reads it.
func Dump(ctx context.Context, db *DB, w io.Writer, cut func() error, progress func(done, total int64)) (Result, error) {
	var res Result
	if err := db.freeze(ctx); err != nil {
		return res, err
	}
	defer db.unfreeze(ctx)
	tables, views, total, err := db.list(ctx, &res)
	if err != nil {
		return res, err
	}
	put := func(parts ...[]byte) error {
		for _, p := range parts {
			if _, err := w.Write(p); err != nil {
				return err
			}
		}
		return cut()
	}
	end := []byte(";\n")
	var done int64
	for _, t := range tables {
		def, _, err := db.table(ctx, "SHOW CREATE TABLE "+quoteName(t))
		if err != nil || len(def) != 1 || len(def[0]) < 2 {
			return res, fmt.Errorf("table %s : %w", t, errors.Join(errors.New("définition illisible"), err))
		}
		if err := put([]byte(def[0][1]), end); err != nil {
			return res, err
		}
		seen, _, err := db.inserts(ctx, t, func(statement []byte, n int64) error {
			if err := put(statement, end); err != nil {
				return err
			}
			if done += n; progress != nil {
				progress(done, max(total, done))
			}
			return nil
		})
		if err != nil {
			return res, fmt.Errorf("table %s : %w", t, err)
		}
		res.Tables++
		res.Rows += seen.rows
	}

	type made struct {
		object
		def, mode string
	}
	var list []made
	for _, o := range db.objects(ctx, views, &res) {
		def, mode, err := db.definition(ctx, o)
		if err != nil {
			res.Left = append(res.Left, Left{o.label(), short(err)})
			continue
		}
		list = append(list, made{o, def, mode})
	}
	for len(list) > 0 {
		// A view comes after those it names.
		i := slices.IndexFunc(list, func(m made) bool {
			return m.kind != "VIEW" || !slices.ContainsFunc(list, func(o made) bool {
				return o.kind == "VIEW" && o.name != m.name && strings.Contains(m.def, quoteName(o.name))
			})
		})
		m := list[max(i, 0)]
		list = slices.Delete(list, max(i, 0), max(i, 0)+1)
		mark := delimiter(m.def)
		var b bytes.Buffer
		fmt.Fprintf(&b, "SET sql_mode=%s;\nDELIMITER %s\n%s\n%s\nDELIMITER ;\nSET sql_mode='%s';\n", literal(nil, text, []byte(m.mode)), mark, m.def, mark, plainMode)
		if err := put(b.Bytes()); err != nil {
			return res, err
		}
		res.Others++
	}
	return res, ctx.Err()
}

// delimiter is something def does not hold: its body has semicolons.
func delimiter(def string) string {
	mark := "//"
	for i := 1; strings.Contains(def, mark); i++ {
		mark = "//" + strconv.Itoa(i) + "//"
	}
	return mark
}
