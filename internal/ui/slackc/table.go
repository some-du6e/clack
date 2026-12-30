package slackc

import (
	"strconv"
	"strings"

	"github.com/some-du6e/clack/internal/ui/slackc/css"
)

// Table layout for a Page: CSS's automatic table layout, in outline.
// Columns are as wide as their content asks, between each cell's
// min-content and max-content widths, with percentage and pixel widths
// first; rows as tall as their tallest cell; colspan and rowspan hold.
// Borders don't collapse, and row and group borders aren't drawn.
// (Plugin trees keep the engine's flex approximation of tables.)

const (
	intrNone uint8 = iota
	intrMin        // measuring min-content: percentages are auto, a %-capped image is 0
	intrMax        // measuring max-content: percentages are auto
)

const tableMaxCols = 100

type tcell struct {
	b          *box
	col        int
	cols, rows int
	need       float32 // border-box height its content needs
}

type trow struct {
	b, group *box // nil: cells straight in the group or table
	cells    []tcell
	stack    bool // cells under each other, full width (display:block cells, captions)
	h, y     float32
}

type tcol struct {
	min, max, px, pct float32
}

func inTable(k *box) bool {
	return k.kind != kText && k.st.Display != css.DisplayNone && !outOfFlow(&k.st)
}

// tableRows is the table's rows, through its row groups.
func tableRows(b *box) []trow {
	var rows []trow
	var collect func(kids []*box, group *box)
	collect = func(kids []*box, group *box) {
		anon := -1
		for _, k := range kids {
			if !inTable(k) {
				continue
			}
			tag := ""
			if k.n != nil {
				tag = k.n.T
			}
			switch {
			case k.st.Display == css.DisplayTableRow:
				r := trow{b: k, group: group}
				for _, c := range k.lk {
					if inTable(c) {
						r.cells = append(r.cells, tcell{b: c})
						r.stack = r.stack || c.st.Display != css.DisplayTableCell && c.kind != kAnon
					}
				}
				rows = append(rows, r)
				anon = -1
			case group == nil && (tag == "tbody" || tag == "thead" || tag == "tfoot"):
				collect(k.lk, k)
				anon = -1
			case k.st.Display == css.DisplayTableCell:
				if anon < 0 {
					anon = len(rows)
					rows = append(rows, trow{group: group})
				}
				rows[anon].cells = append(rows[anon].cells, tcell{b: k})
			default:
				rows = append(rows, trow{group: group, cells: []tcell{{b: k}}, stack: true})
				anon = -1
			}
		}
	}
	collect(b.lk, nil)
	return rows
}

func spanAttr(b *box, name string) int {
	if b.n == nil {
		return 1
	}
	s, _ := b.n.AttrString(name)
	n, err := strconv.Atoi(strings.TrimSpace(s))
	if err != nil || n < 1 {
		return 1
	}
	return min(n, tableMaxCols)
}

// place assigns columns, skipping those a rowspan above holds.
func placeCells(rows []trow) (ncol int) {
	var held []int // rows each column is still held for
	for i := range rows {
		r := &rows[i]
		if r.stack {
			continue
		}
		col := 0
		for j := range r.cells {
			c := &r.cells[j]
			for col < len(held) && held[col] > 0 {
				col++
			}
			col = min(col, tableMaxCols-1)
			c.col = col
			c.cols = min(spanAttr(c.b, "colspan"), tableMaxCols-col)
			c.rows = min(spanAttr(c.b, "rowspan"), len(rows)-i)
			for col+c.cols > len(held) {
				held = append(held, 0)
			}
			for k := col; k < col+c.cols; k++ {
				held[k] = c.rows
			}
			col += c.cols
		}
		for k := range held {
			if held[k] > 0 {
				held[k]--
			}
		}
	}
	return len(held)
}

// intrinsic is a cell's min-content and max-content border-box widths,
// measured once a layout: nested tables would otherwise measure their
// cells again for every table around them.
func (v *View) intrinsic(b *box) (float32, float32) {
	if b.intrGen == v.layGen {
		return b.intrMin, b.intrMax
	}
	save := v.intr
	v.intr = intrMin
	v.layout(b, lc{availW: 0, cbW: 0, cbH: -1, shrink: true, measure: true, bfc: true, autoMinW: true})
	mn := b.w
	v.intr = intrMax
	v.layout(b, lc{availW: inf, cbW: inf, cbH: -1, shrink: true, measure: true, bfc: true, autoMinW: true})
	mx := max(b.w, mn)
	v.intr = save
	b.intrGen, b.intrMin, b.intrMax = v.layGen, mn, mx
	return mn, mx
}

// widen grows the columns' field to hold want across a span.
func widen(cols []tcol, want float32, field func(*tcol) *float32) {
	have, weight := float32(0), float32(0)
	for i := range cols {
		have += *field(&cols[i])
		weight += cols[i].max
	}
	if want <= have {
		return
	}
	for i := range cols {
		share := 1 / float32(len(cols))
		if weight > 0 {
			share = cols[i].max / weight
		}
		*field(&cols[i]) += (want - have) * share
	}
}

// columnWidths shares avail among the columns.
func columnWidths(cols []tcol, avail float32) []float32 {
	out := make([]float32, len(cols))
	rest := avail
	for i := range cols {
		out[i] = cols[i].min
		rest -= cols[i].min
	}
	if rest <= 0 {
		return out
	}
	// percentage columns first, then pixel widths, then content
	for tier := 0; tier < 3 && rest > 0; tier++ {
		want := make([]float32, len(cols))
		sum := float32(0)
		for i, c := range cols {
			t := float32(0)
			switch {
			case tier == 0 && c.pct > 0:
				t = c.pct / 100 * avail
			case tier == 1 && c.pct == 0 && c.px > 0:
				t = c.px
			case tier == 2 && c.pct == 0 && c.px == 0:
				t = c.max
			}
			want[i] = max(t-out[i], 0)
			sum += want[i]
		}
		if sum <= 0 {
			continue
		}
		f := min(rest/sum, 1)
		for i := range cols {
			out[i] += want[i] * f
		}
		rest -= sum * f
	}
	if rest <= 0.01 {
		return out
	}
	// left over: the auto columns', by content; else everyone's
	auto := func(c tcol) bool { return c.pct == 0 && c.px == 0 }
	weight, n := float32(0), 0
	for _, c := range cols {
		if auto(c) {
			weight += c.max
			n++
		}
	}
	all := n == 0
	if all {
		for _, c := range cols {
			weight += max(c.px, c.max)
			n++
		}
	}
	for i, c := range cols {
		if !all && !auto(c) {
			continue
		}
		w := c.max
		if all {
			w = max(c.px, c.max)
		}
		if weight > 0 {
			out[i] += rest * w / weight
		} else {
			out[i] += rest / float32(n)
		}
	}
	return out
}

func (v *View) layoutTable(b *box, cw, ch, avail, lo, hi float32, c lc) (float32, float32) {
	cx := b.bd[3] + b.pad[3]
	cy := b.bd[0] + b.pad[0]
	sp := 2 * v.dp // cellspacing's default
	if b.n != nil {
		if s, ok := attrNum(b.n, "cellspacing"); ok {
			sp = min(max(s, 0), 100) * v.dp
		}
	}
	for _, k := range b.lk {
		if k.kind != kText && k.st.Display != css.DisplayNone && outOfFlow(&k.st) {
			k.staticX, k.staticY, k.staticLP = cx, cy, b
		}
	}
	rows := tableRows(b)
	ncol := placeCells(rows)
	cols := make([]tcol, ncol)
	stackMin, stackMax := float32(0), float32(0)
	for span := 0; span < 2; span++ { // one-column cells first
		for i := range rows {
			for j := range rows[i].cells {
				cl := &rows[i].cells[j]
				k := cl.b
				if rows[i].stack {
					if span == 0 {
						mn, mx := v.intrinsic(k)
						stackMin, stackMax = max(stackMin, mn), max(stackMax, mx)
					}
					continue
				}
				if (cl.cols > 1) != (span == 1) {
					continue
				}
				mn, mx := v.intrinsic(k)
				v.edges(k, 0)
				px, pct := float32(0), float32(0)
				if w := k.st.Width; w.Kind == css.LenFixed {
					if w.Pct > 0 && w.Px == 0 {
						pct = min(w.Pct, 100)
					} else if w.Pct == 0 {
						px = v.length(w, 0)
						if k.st.BoxSizing != css.BorderBox {
							px += k.hpad()
						}
						px = max(px, mn)
					}
				}
				part := cols[cl.col : cl.col+cl.cols]
				gaps := sp * float32(cl.cols-1)
				widen(part, mn-gaps, func(c *tcol) *float32 { return &c.min })
				widen(part, mx-gaps, func(c *tcol) *float32 { return &c.max })
				if cl.cols == 1 {
					part[0].px, part[0].pct = max(part[0].px, px), max(part[0].pct, pct)
				}
			}
		}
	}
	gaps := float32(0)
	if ncol > 0 {
		gaps = sp * float32(ncol+1)
	}
	minSum, maxSum := gaps, gaps
	for i := range cols {
		cols[i].max = max(cols[i].max, cols[i].min)
		minSum += cols[i].min
		maxSum += max(cols[i].max, cols[i].px)
	}
	minSum, maxSum = max(minSum, stackMin), max(maxSum, stackMax)

	var w float32
	switch {
	case c.fixedW:
		w = cw
	case c.autoMinW:
		w = minSum
	default:
		if sw := v.specW(b, c.cbW); sw >= 0 {
			w = sw
		} else {
			w = min(avail, maxSum)
		}
		w = clampF(w, lo, hi)
	}
	w = max(w, minSum)
	// measuring an outer table's columns: only the width matters
	if v.intr != intrNone && c.measure {
		v.unplaced++
		return w, max(ch, 0)
	}
	widths := columnWidths(cols, w-gaps)
	at := make([]float32, ncol+1) // each column's left edge
	at[0] = sp
	for i := range widths {
		at[i+1] = at[i] + widths[i] + sp
	}
	cellW := func(r *trow, cl *tcell) float32 {
		if r.stack {
			return w
		}
		return at[cl.col+cl.cols] - at[cl.col] - sp
	}

	// heights
	for i := range rows {
		r := &rows[i]
		if r.b != nil {
			if h := r.b.st.Height; h.Kind == css.LenFixed && h.Pct == 0 {
				r.h = v.length(h, 0)
			}
		}
		for j := range r.cells {
			cl := &r.cells[j]
			k := cl.b
			fw := cellW(r, cl)
			v.layout(k, lc{availW: fw, cbW: fw, cbH: -1, measure: true, bfc: true, fixedW: true, fixW: fw})
			// a cell's height is a minimum
			cl.need = max(k.h, k.contentH+k.bd[0]+k.bd[2])
			if r.stack {
				r.h += cl.need
			} else if cl.rows == 1 {
				r.h = max(r.h, cl.need)
			}
		}
	}
	for i := range rows {
		r := &rows[i]
		if r.stack {
			continue
		}
		for _, cl := range r.cells {
			if cl.rows < 2 {
				continue
			}
			have := sp * float32(cl.rows-1)
			for k := i; k < i+cl.rows; k++ {
				have += rows[k].h
			}
			if cl.need > have {
				rows[i+cl.rows-1].h += cl.need - have
			}
		}
	}

	y := sp
	for i := range rows {
		rows[i].y = y
		y += rows[i].h + sp
	}
	total := y
	if len(rows) == 0 {
		total = 0
	}

	// a measure needs only the size. Placing lays every cell out a second
	// time, which in nested tables doubles the work at every level
	if c.measure {
		v.unplaced++
		return w, max(ch, total)
	}

	// positions: groups in the table, rows in their group, cells in their row
	wrap := func(k, parent *box, x, y, w, h float32) {
		k.x, k.y, k.w, k.h = x, y, w, h
		k.m, k.pad, k.bd = [4]float32{}, [4]float32{}, [4]float32{}
		k.contentW, k.contentH = w, h
		k.base, k.lastBase = -1, -1
		k.runs = k.runs[:0]
		k.lp, k.lastOK = parent, false
	}
	var group *box
	for i := range rows {
		r := &rows[i]
		parent, ox, oy := b, cx, cy
		if r.group != nil {
			if r.group != group {
				group = r.group
				end := r.y + r.h
				for k := i + 1; k < len(rows) && rows[k].group == group; k++ {
					end = rows[k].y + rows[k].h
				}
				wrap(group, b, cx, cy+r.y, w, end-r.y)
			}
			parent, ox, oy = group, 0, -(group.y - cy)
		}
		if r.b != nil {
			wrap(r.b, parent, ox, oy+r.y, w, r.h)
			parent, ox, oy = r.b, 0, -r.y
		}
		sy := float32(0)
		for j := range r.cells {
			cl := &r.cells[j]
			k := cl.b
			fw := cellW(r, cl)
			h := r.h
			x := float32(0)
			if r.stack {
				h = cl.need
			} else {
				x = at[cl.col]
				for n := i + 1; n < i+cl.rows; n++ {
					h += sp + rows[n].h
				}
			}
			off := float32(0)
			switch k.st.VerticalAlign {
			case css.VATop:
			case css.VABottom:
				off = h - cl.need
			default: // cells are middle unless told otherwise
				off = (h - cl.need) / 2
			}
			kc := lc{availW: fw, cbW: fw, cbH: h, measure: c.measure, bfc: true, fixedW: true, fixW: fw, fixedH: true, fixH: h}
			if off >= 1 {
				save := k.st.Padding[0]
				v.edges(k, fw)
				k.st.Padding[0] = css.Px((k.pad[0] + off) / v.dp)
				v.layout(k, kc)
				k.st.Padding[0] = save
			} else {
				v.layout(k, kc)
			}
			k.lp = parent
			k.x, k.y = ox+x, oy+r.y+sy
			if r.stack {
				sy += h
			}
			if b.base < 0 && k.base >= 0 {
				b.base = cy + r.y + k.base
			}
		}
	}
	return w, max(ch, total)
}
