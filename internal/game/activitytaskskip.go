package game

// 补丁 43 (2026-12-08): task pages whose list names tasks that have no row in
// the task table. 5344, 5406, 5714, 5751 and 50603 each list one to four of
// them (20107, 20307, 20991, 211006, 21964-21967: neither the client's nor
// the server's task_data_template has them, the other regions' tables don't
// either), so the server could only hand the client an id it cannot build a
// task from. Built from the table alone, no official reference.

// knownTasks is ids without the ones taskConfigs has no row for. The slice
// itself comes back when every id is known (the usual case), so nothing is
// copied for the activities that were fine.
func knownTasks(ids []uint32) []uint32 {
	missing := 0
	for _, id := range ids {
		if _, ok := taskConfigs[id]; !ok {
			missing++
		}
	}
	if missing == 0 {
		return ids
	}
	known := make([]uint32, 0, len(ids)-missing)
	for _, id := range ids {
		if _, ok := taskConfigs[id]; ok {
			known = append(known, id)
		}
	}
	return known
}
