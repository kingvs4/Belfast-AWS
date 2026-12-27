package game

// 夜班修复窗口 A4 (2026-12-06): Capsule Rerun package activities the server
// can't run yet.
//
// A commander who picks a rerun package gets all of its activities (permanent.go
// commanderActivities, rerun.go handleRerunActivate) whatever their global time.
// This one has a client page that asks the server for something it doesn't
// do, so a player would meet a half-built entrance:
//
//   - 1000150 (type 58, SHIP_BUFF, package 9): the page promises an experience
//     bonus (activity_expup_ship) that no battle settlement applies.
//   (1000155, type 10 GRAFTING, was withheld here until 夜班 12 implemented it.)
//
// It is left out of the package's activities until someone implements
// them: delete the id from the map to give them back. A GM can still open one
// globally from the activity manager; the guard is only on the package.
//
// Not withheld (decision log D007): 1000146 (type 27, a shop street hint with
// no server operation), 1000147 / 1000152 / 1000153 (implemented in 02-05).
var rerunWithheld = map[uint32]bool{
	1000150: true,
}
