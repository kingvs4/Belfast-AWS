package game

import (
	"context"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ggmolly/belfast/internal/connection"
	"github.com/ggmolly/belfast/internal/db"
	"github.com/ggmolly/belfast/internal/gamedata"
	"github.com/ggmolly/belfast/internal/protobuf"
	"google.golang.org/protobuf/proto"
)

// 补丁 129 (2026-12-12): the coloring activity (coloring.go). Before this no
// test called its entries: CS_26008 fetch, CS_26004 paint cells, CS_26006
// clear a blank picture, CS_26002 the award of a finished picture. The data:
// type 43 has 4890 / 5189 / 5780 / 50414 (all "stop": the tests open them),
// seven pictures each. 5189 has pictures 99-105 (99: 592 cells, colors 1-6),
// pigments 60333-60339 (virtual_type 4), awards 901522-901528 in
// server/coloring_awards.json: 901522 two draws from T3 books 16003 / 16013 /
// 16023, 901523 [8 60025 2] (红包, virtual_type 11, kept as a virtual item).
// 4890's awards 99932-99938 are in no award entry. No picture in the data is
// blank: the blank tests turn 104 / 105 into blank ones for the test.

const (
	cl129Act   = 5189  // pictures 99-105, pigments 60333-60339
	cl129Old   = 4890  // pictures 92-98, awards with no coloring_awards.json entry
	cl129Other = 50116 // type 129 (City Rebuild)
	cl129First = 99
	cl129Red   = 60025
)

var cl129Books = []uint32{16003, 16013, 16023}

func cl129Cells(t *testing.T, g *Game, commander, act, group uint32) map[[2]uint32]uint32 {
	t.Helper()
	rows, err := g.DB.ListColoringCells(context.Background(), db.ListColoringCellsParams{CommanderID: commander, ActivityID: act, GroupID: group})
	must(t, err)
	out := map[[2]uint32]uint32{}
	for _, row := range rows {
		out[[2]uint32{row.Row, row.Col}] = row.Color
	}
	return out
}

func cl129Awards(t *testing.T, g *Game, commander, act uint32) map[uint32]db.Drops {
	t.Helper()
	rows, err := g.DB.ListColoringAwards(context.Background(), db.ListColoringAwardsParams{CommanderID: commander, ActivityID: act})
	must(t, err)
	out := map[uint32]db.Drops{}
	for _, row := range rows {
		out[row.GroupID] = row.Drops
	}
	return out
}

// cl129Fill writes cells straight into the table.
func cl129Fill(t *testing.T, g *Game, commander, act, group uint32, cells [][3]uint32) {
	t.Helper()
	for len(cells) > 0 {
		n := min(len(cells), 100)
		var b strings.Builder
		args := make([]any, 0, n*6)
		b.WriteString("INSERT INTO commander_coloring_cells (commander_id, activity_id, group_id, row, col, color) VALUES ")
		for i, cell := range cells[:n] {
			if i > 0 {
				b.WriteString(", ")
			}
			b.WriteString("(?, ?, ?, ?, ?, ?)")
			args = append(args, commander, act, group, cell[0], cell[1], cell[2])
		}
		b.WriteString(" ON CONFLICT (commander_id, activity_id, group_id, row, col) DO UPDATE SET color = excluded.color")
		manualSQL(t, g, b.String(), args...)
		cells = cells[n:]
	}
}

// cl129Awarded marks pictures as awarded (no drops).
func cl129Awarded(t *testing.T, g *Game, commander, act uint32, groups ...uint32) {
	t.Helper()
	for _, group := range groups {
		manualSQL(t, g, "INSERT INTO commander_coloring_awards (commander_id, activity_id, group_id) VALUES (?, ?, ?)", commander, act, group)
	}
}

func cl129Paint(t *testing.T, g *Game, c *connection.Client, act, picture uint32, cells ...[3]uint32) {
	t.Helper()
	req := &protobuf.CS_26004{Id: proto.Uint32(picture), ActId: proto.Uint32(act)}
	for _, cell := range cells {
		req.CellList = append(req.CellList, &protobuf.CELLSINFO{Row: proto.Uint32(cell[0]), Column: proto.Uint32(cell[1]), Color: proto.Uint32(cell[2])})
	}
	must(t, g.handleColoringCell(c, req))
}

func cl129Clear(t *testing.T, g *Game, c *connection.Client, act, picture uint32) {
	t.Helper()
	must(t, g.handleColoringClear(c, &protobuf.CS_26006{Id: proto.Uint32(picture), ActId: proto.Uint32(act)}))
}

func cl129Achieve(t *testing.T, g *Game, c *connection.Client, act, picture uint32) {
	t.Helper()
	must(t, g.handleColoringAchieve(c, &protobuf.CS_26002{Id: proto.Uint32(picture), ActId: proto.Uint32(act)}))
}

func cl129Fetch(t *testing.T, g *Game, c *connection.Client, act uint32) {
	t.Helper()
	must(t, g.handleColoringFetch(c, &protobuf.CS_26008{ActId: proto.Uint32(act)}))
}

// cl129Pick is the first n cells of a picture with a color.
func cl129Pick(t *testing.T, group, color uint32, n int) [][3]uint32 {
	t.Helper()
	var out [][3]uint32
	for _, cell := range coloringGroups[group].Cells {
		if cell[2] == color && len(out) < n {
			out = append(out, cell)
		}
	}
	if len(out) < n {
		t.Fatalf("picture %d has %d cells of color %d", group, len(out), color)
	}
	return out
}

// cl129Missing is a cell of a picture's grid the template leaves out, color 1.
func cl129Missing(t *testing.T, group uint32) [3]uint32 {
	t.Helper()
	in := map[[2]uint32]bool{}
	for _, cell := range coloringGroups[group].Cells {
		in[[2]uint32{cell[0], cell[1]}] = true
	}
	for row := uint32(0); row <= 21; row++ {
		for col := uint32(0); col <= 36; col++ {
			if !in[[2]uint32{row, col}] {
				return [3]uint32{row, col, 1}
			}
		}
	}
	t.Fatalf("picture %d covers its grid", group)
	return [3]uint32{}
}

// cl129Pigment is 5189's pigment of a color (the same list for 99-105).
func cl129Pigment(color uint32) uint32 {
	return coloringGroups[cl129First].ColorIDList[color-1]
}

func cl129Pigments(t *testing.T, g *Game, commander, amount uint32) {
	t.Helper()
	for _, item := range coloringGroups[cl129First].ColorIDList {
		cr128Give(t, g, commander, item, amount)
	}
}

func cl129BookTotal(t *testing.T, g *Game, commander uint32) uint32 {
	t.Helper()
	total := uint32(0)
	for _, book := range cl129Books {
		total += mgItem(t, g, commander, book)
	}
	return total
}

// cl129OpenFrom makes activity id run from start, for a month, until the test ends.
func cl129OpenFrom(t *testing.T, id uint32, start time.Time) {
	t.Helper()
	original, ok := activityConfigs[id]
	if !ok {
		t.Fatalf("activity %d is not in activity_template", id)
	}
	open := original
	open.Time = gamedata.Window{Start: start, End: time.Now().Add(30 * day)}
	activityConfigs[id] = open
	t.Cleanup(func() { activityConfigs[id] = original })
}

func cl129Open(t *testing.T) (*Game, *connection.Client, uint32) {
	t.Helper()
	g, player, _ := fullManualFixture(t)
	openForTest(t, cl129Act)
	return g, &connection.Client{CommanderID: player.ID}, player.ID
}

func TestCL129DataAndClosed(t *testing.T) {
	g, player, _ := fullManualFixture(t)
	id := player.ID
	c := &connection.Client{CommanderID: id}

	// the data the tests rely on
	for _, act := range []uint32{cl129Act, cl129Old} {
		config, ok := activityConfigs[act]
		if !ok || config.Type != activityTypeColoring {
			t.Fatalf("activity %d: %v, type %d", act, ok, config.Type)
		}
	}
	picture := coloringGroups[cl129First]
	if len(picture.Cells) != 592 || picture.Blank != 0 || !reflect.DeepEqual(picture.ColorIDList, []uint32{60333, 60334, 60335, 60336, 60337, 60338, 60339}) {
		t.Fatalf("picture 99: %d cells, blank %d, pigments %v", len(picture.Cells), picture.Blank, picture.ColorIDList)
	}
	if got := coloringAwards[901523].Drops; !reflect.DeepEqual(got, [][3]uint32{{8, cl129Red, 2}}) {
		t.Fatalf("901523: %v", got)
	}
	if random := coloringAwards[901522].Random; len(random) != 1 || random[0].Count != 2 || len(random[0].Pool) != 3 {
		t.Fatalf("901522: %v", random)
	}
	if _, ok := coloringAwards[99932]; ok {
		t.Fatal("99932 has an award entry")
	}

	cell := picture.Cells[0]
	cl129Pigments(t, g, id, 5)
	cl129Fill(t, g, id, cl129Act, 100, coloringGroups[100].Cells)
	check := func(act uint32, name string) {
		t.Helper()
		cl129Fetch(t, g, c, act)
		cl129Paint(t, g, c, act, cl129First, cell)
		if n := len(cl129Cells(t, g, id, act, cl129First)); n != 0 {
			t.Fatalf("%s: %d cells painted", name, n)
		}
		if got := cr128VItem(t, g, id, cl129Pigment(cell[2])); got != 5 {
			t.Fatalf("%s: pigment %d", name, got)
		}
		cl129Fill(t, g, id, act, cl129First, picture.Cells)
		cl129Achieve(t, g, c, act, cl129First)
		if n := len(cl129Awards(t, g, id, act)); n != 0 {
			t.Fatalf("%s: %d awards", name, n)
		}
		manualSQL(t, g, "DELETE FROM commander_coloring_cells WHERE commander_id = ? AND activity_id = ? AND group_id = ?", id, act, cl129First)
	}
	// closed, open but not a coloring activity, unknown
	check(cl129Act, "a closed activity")
	openForTest(t, cl129Other)
	check(cl129Other, "type 129")
	check(999999, "an unknown activity")
	// 5189 itself, open, with another type: refused for the type, not for
	// lacking picture 99 (50116 has no picture 99 at all)
	original := activityConfigs[cl129Act]
	retyped := original
	retyped.Type = activityConfigs[cl129Other].Type
	retyped.Time = gamedata.Window{Always: true}
	if retyped.Type == activityTypeColoring {
		t.Fatalf("activity %d is a coloring activity", cl129Other)
	}
	activityConfigs[cl129Act] = retyped
	t.Cleanup(func() { activityConfigs[cl129Act] = original })
	check(cl129Act, "5189 as another type")
	activityConfigs[cl129Act] = original

	// once it runs, the same requests go through
	openForTest(t, cl129Act)
	cl129Fetch(t, g, c, cl129Act)
	cl129Paint(t, g, c, cl129Act, cl129First, cell)
	if got := cl129Cells(t, g, id, cl129Act, cl129First); len(got) != 1 || got[[2]uint32{cell[0], cell[1]}] != cell[2] {
		t.Fatalf("open: cells %v", got)
	}
	cl129Fill(t, g, id, cl129Act, cl129First, picture.Cells)
	cl129Achieve(t, g, c, cl129Act, cl129First)
	if _, ok := cl129Awards(t, g, id, cl129Act)[cl129First]; !ok {
		t.Fatal("open: picture 99 not awarded")
	}
	cl129Fetch(t, g, c, cl129Act)
}

func TestCL129Paint(t *testing.T) {
	g, c, id := cl129Open(t)
	ones := cl129Pick(t, cl129First, 1, 3)
	two := cl129Pick(t, cl129First, 2, 1)[0]
	p1, p2 := cl129Pigment(1), cl129Pigment(2)
	at := func(cell [3]uint32) [2]uint32 { return [2]uint32{cell[0], cell[1]} }
	state := func() (map[[2]uint32]uint32, uint32, uint32) {
		t.Helper()
		return cl129Cells(t, g, id, cl129Act, cl129First), cr128VItem(t, g, id, p1), cr128VItem(t, g, id, p2)
	}

	// one cell, one pigment of its color
	cr128Give(t, g, id, p1, 1)
	cl129Paint(t, g, c, cl129Act, cl129First, ones[0])
	if cells, n1, _ := state(); len(cells) != 1 || cells[at(ones[0])] != 1 || n1 != 0 {
		t.Fatalf("one cell: %v, pigment %d", cells, n1)
	}

	// painted again, a wrong color, color 0, a cell the picture hasn't, the
	// same cell twice: refused, nothing spent
	cr128Give(t, g, id, p1, 5)
	cr128Give(t, g, id, p2, 5)
	wrong, zero := ones[1], ones[1]
	wrong[2], zero[2] = 2, 0
	for name, req := range map[string][][3]uint32{
		"painted again":      {ones[0]},
		"a wrong color":      {wrong},
		"color 0":            {zero},
		"not in the picture": {cl129Missing(t, cl129First)},
		"the same cell twice": {ones[1], ones[1]},
	} {
		cl129Paint(t, g, c, cl129Act, cl129First, req...)
		if cells, n1, n2 := state(); len(cells) != 1 || cells[at(ones[0])] != 1 || n1 != 5 || n2 != 5 {
			t.Fatalf("%s: %v, pigments %d / %d", name, cells, n1, n2)
		}
	}

	// one pigment short: no cell of the request is painted
	cr128Give(t, g, id, p1, 1)
	cl129Paint(t, g, c, cl129Act, cl129First, ones[1], ones[2])
	if cells, n1, _ := state(); len(cells) != 1 || n1 != 1 {
		t.Fatalf("one pigment short: %v, pigment %d", cells, n1)
	}

	// enough: one pigment per cell, of its color
	cr128Give(t, g, id, p1, 2)
	cr128Give(t, g, id, p2, 1)
	cl129Paint(t, g, c, cl129Act, cl129First, ones[1], ones[2], two)
	want := map[[2]uint32]uint32{at(ones[0]): 1, at(ones[1]): 1, at(ones[2]): 1, at(two): 2}
	if cells, n1, n2 := state(); !reflect.DeepEqual(cells, want) || n1 != 0 || n2 != 0 {
		t.Fatalf("three cells: %v, pigments %d / %d", cells, n1, n2)
	}

	// the next picture (99 isn't awarded) and a picture of another activity
	cl129Pigments(t, g, id, 3)
	cl129Paint(t, g, c, cl129Act, 100, coloringGroups[100].Cells[0])
	cl129Paint(t, g, c, cl129Act, 92, coloringGroups[92].Cells[0])
	if n100, n92 := len(cl129Cells(t, g, id, cl129Act, 100)), len(cl129Cells(t, g, id, cl129Act, 92)); n100 != 0 || n92 != 0 {
		t.Fatalf("other pictures: %d / %d cells", n100, n92)
	}
	for _, item := range coloringGroups[cl129First].ColorIDList {
		if got := cr128VItem(t, g, id, item); got != 3 {
			t.Fatalf("other pictures: pigment %d is %d", item, got)
		}
	}

	// no cell at all
	cl129Paint(t, g, c, cl129Act, cl129First)
	if cells, _, _ := state(); !reflect.DeepEqual(cells, want) {
		t.Fatalf("no cell: %v", cells)
	}
}

func TestCL129Achieve(t *testing.T) {
	g, c, id := cl129Open(t)
	cells := coloringGroups[cl129First].Cells
	books := cl129BookTotal(t, g, id)

	// one cell short
	cl129Fill(t, g, id, cl129Act, cl129First, cells[:len(cells)-1])
	cl129Achieve(t, g, c, cl129Act, cl129First)
	if n, got := len(cl129Awards(t, g, id, cl129Act)), cl129BookTotal(t, g, id); n != 0 || got != books {
		t.Fatalf("one cell short: %d awards, books %d (had %d)", n, got, books)
	}

	// finished, but the second picture is asked for
	cl129Fill(t, g, id, cl129Act, cl129First, cells[len(cells)-1:])
	cl129Fill(t, g, id, cl129Act, 100, coloringGroups[100].Cells)
	cl129Achieve(t, g, c, cl129Act, 100)
	if n := len(cl129Awards(t, g, id, cl129Act)); n != 0 {
		t.Fatalf("the second before the first: %d awards", n)
	}

	// the first: two T3 books, kept with the award
	cl129Achieve(t, g, c, cl129Act, cl129First)
	drops, ok := cl129Awards(t, g, id, cl129Act)[cl129First]
	count := uint32(0)
	for _, drop := range drops {
		if drop[0] != dropTypeItem || !slices.Contains(cl129Books, drop[1]) {
			t.Fatalf("picture 99 drop %v", drop)
		}
		count += drop[2]
	}
	if !ok || count != 2 || cl129BookTotal(t, g, id) != books+2 {
		t.Fatalf("picture 99: %v %v, books %d (had %d)", ok, drops, cl129BookTotal(t, g, id), books)
	}

	// once only
	cl129Achieve(t, g, c, cl129Act, cl129First)
	if n, got := len(cl129Awards(t, g, id, cl129Act)), cl129BookTotal(t, g, id); n != 1 || got != books+2 {
		t.Fatalf("again: %d awards, books %d", n, got)
	}

	// the second: two red envelopes
	red := cr128VItem(t, g, id, cl129Red)
	cl129Achieve(t, g, c, cl129Act, 100)
	if got := cl129Awards(t, g, id, cl129Act)[100]; !reflect.DeepEqual(got, db.Drops{{8, cl129Red, 2}}) {
		t.Fatalf("picture 100: %v", got)
	}
	if got := cr128VItem(t, g, id, cl129Red); got != red+2 {
		t.Fatalf("picture 100: red envelopes %d (had %d)", got, red)
	}

	// the third is the one being painted now
	third := coloringGroups[101].Cells[0]
	cr128Give(t, g, id, cl129Pigment(third[2]), 1)
	cl129Paint(t, g, c, cl129Act, 101, third)
	if n := len(cl129Cells(t, g, id, cl129Act, 101)); n != 1 {
		t.Fatalf("picture 101: %d cells", n)
	}

	// an award with no coloring_awards.json entry: awarded, with no drops
	openForTest(t, cl129Old)
	cl129Fill(t, g, id, cl129Old, 92, coloringGroups[92].Cells)
	cl129Achieve(t, g, c, cl129Old, 92)
	if got, ok := cl129Awards(t, g, id, cl129Old)[92]; !ok || len(got) != 0 {
		t.Fatalf("picture 92: %v %v", ok, got)
	}
}

func TestCL129DayGate(t *testing.T) {
	g, player, _ := fullManualFixture(t)
	id := player.ID
	c := &connection.Client{CommanderID: id}
	cl129Pigments(t, g, id, 10)
	paint := func(picture uint32) int {
		t.Helper()
		cl129Paint(t, g, c, cl129Act, picture, coloringGroups[picture].Cells[0])
		return len(cl129Cells(t, g, id, cl129Act, picture))
	}

	// day 2 of the activity: the first two pictures
	cl129OpenFrom(t, cl129Act, startOfDay(time.Now()).AddDate(0, 0, -1).Add(time.Hour))
	if n := paint(cl129First); n != 1 {
		t.Fatalf("day 2, picture 99: %d cells", n)
	}
	cl129Awarded(t, g, id, cl129Act, cl129First)
	if n := paint(100); n != 1 {
		t.Fatalf("day 2, picture 100: %d cells", n)
	}
	cl129Awarded(t, g, id, cl129Act, 100)
	if n := paint(101); n != 0 {
		t.Fatalf("day 2, picture 101: %d cells", n)
	}

	// day 3: the third
	cl129OpenFrom(t, cl129Act, startOfDay(time.Now()).AddDate(0, 0, -2).Add(time.Hour))
	if n := paint(101); n != 1 {
		t.Fatalf("day 3, picture 101: %d cells", n)
	}
	cl129Awarded(t, g, id, cl129Act, 101)
	if n := paint(102); n != 0 {
		t.Fatalf("day 3, picture 102: %d cells", n)
	}
}

func TestCL129Blank(t *testing.T) {
	g, c, id := cl129Open(t)
	const last = 105
	cl129Awarded(t, g, id, cl129Act, 99, 100, 101, 102, 103, 104)
	cells := func(group uint32) map[[2]uint32]uint32 {
		t.Helper()
		return cl129Cells(t, g, id, cl129Act, group)
	}

	// a picture with a template isn't cleared
	cl129Fill(t, g, id, cl129Act, last, [][3]uint32{{0, 0, 1}, {1, 1, 2}})
	cl129Clear(t, g, c, cl129Act, last)
	if n := len(cells(last)); n != 2 {
		t.Fatalf("clear a template picture: %d cells left", n)
	}

	// 104 and 105 made blank
	for _, group := range []uint32{104, last} {
		original := coloringGroups[group]
		blank := original
		blank.Blank = 1
		coloringGroups[group] = blank
		t.Cleanup(func() { coloringGroups[group] = original })
	}
	if b := coloringGroups[last]; b.Theme != [2]uint32{22, 37} || len(b.Colors) != 7 {
		t.Fatalf("picture 105: theme %v, %d colors", b.Theme, len(b.Colors))
	}

	// any cell of the theme, any color, no pigment
	cl129Paint(t, g, c, cl129Act, last, [3]uint32{0, 0, 3}, [3]uint32{22, 37, 7}, [3]uint32{5, 5, 1})
	want := map[[2]uint32]uint32{{0, 0}: 3, {1, 1}: 2, {22, 37}: 7, {5, 5}: 1}
	if got := cells(last); !reflect.DeepEqual(got, want) {
		t.Fatalf("blank: %v", got)
	}

	// painted over, erased with 0
	cl129Paint(t, g, c, cl129Act, last, [3]uint32{0, 0, 5}, [3]uint32{5, 5, 0})
	want = map[[2]uint32]uint32{{0, 0}: 5, {1, 1}: 2, {22, 37}: 7}
	if got := cells(last); !reflect.DeepEqual(got, want) {
		t.Fatalf("painted over / erased: %v", got)
	}

	// out of the theme or the colors: the whole request refused
	for name, cell := range map[string][3]uint32{"row 23": {23, 0, 1}, "column 38": {0, 38, 1}, "color 8": {1, 1, 8}} {
		cl129Paint(t, g, c, cl129Act, last, [3]uint32{2, 2, 1}, cell)
		if got := cells(last); !reflect.DeepEqual(got, want) {
			t.Fatalf("%s: %v", name, got)
		}
	}
	for _, item := range coloringGroups[cl129First].ColorIDList {
		if got := cr128VItem(t, g, id, item); got != 0 {
			t.Fatalf("pigment %d: %d", item, got)
		}
	}

	// a blank picture gives nothing, even with an award and every cell of its
	// template painted
	activity, err := g.runningColoring(context.Background(), id, cl129Act, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if p := activity.pictures[len(activity.pictures)-1]; p.config.ID != last || p.award == 0 {
		t.Fatalf("last picture %d, award %d", p.config.ID, p.award)
	}
	cl129Fill(t, g, id, cl129Act, last, coloringGroups[last].Cells)
	cl129Achieve(t, g, c, cl129Act, last)
	if _, ok := cl129Awards(t, g, id, cl129Act)[last]; ok {
		t.Fatal("blank picture awarded")
	}

	// a blank picture not being painted isn't cleared, the one being painted is
	cl129Fill(t, g, id, cl129Act, 104, [][3]uint32{{3, 3, 1}})
	cl129Clear(t, g, c, cl129Act, 104)
	if n := len(cells(104)); n != 1 {
		t.Fatalf("clear 104: %d cells left", n)
	}
	cl129Clear(t, g, c, cl129Act, last)
	if n, n104 := len(cells(last)), len(cells(104)); n != 0 || n104 != 1 {
		t.Fatalf("clear 105: %d cells left, 104 has %d", n, n104)
	}
}
