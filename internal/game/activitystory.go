package game

import "time"

// 32 (接手窗 2026-12-07): the story tasks of the task activities (task
// sub type 1005, "finish the story mode": target_id lists the story ids,
// target_num how many of them). The client plays a story with
// pg.NewStoryMgr:Play, which sends CS_11017 (UpdateStoryCommand) once per
// story the client hasn't marked played, and the server counts the stories
// toward the tasks that name them. Until now only the two educate stories
// (2000000, 2000082) were counted, so every other 1005 task stayed at 0:
// 51405's 29207 (BossRush Veritas Academy, 20 stories 8181-8200), 1000145's
// 10000534 and the rest.
const taskSubStoryRead = 1005

// activityStoryCounts tells whether a task activity running at now has a
// story task that names story id.
func activityStoryCounts(id uint32, now time.Time) bool {
	// The Omen page names its ordinary story task only in config_client.
	if id == blackSunStory {
		if config, open := openActivity(blackSunActivity, now); open && len(blackSunSchedule(config)) > 0 {
			return true
		}
	}
	for _, activity := range openTaskActivities(now) {
		for _, task := range activity.tasks {
			config, ok := taskConfigs[task.taskID]
			if ok && config.SubType == taskSubStoryRead && config.target.matches(id) {
				return true
			}
		}
	}
	return false
}

// freshActivityStory tells whether story id is one a running task activity
// counts and the commander hasn't read it yet (the story list is checked
// before the story is added to it): each story counts once.
func (tx *Tx) freshActivityStory(id uint32, now time.Time) (bool, error) {
	if !activityStoryCounts(id, now) {
		return false, nil
	}
	stories, err := tx.ListStories(tx.ctx, tx.commanderID)
	if err != nil {
		return false, err
	}
	for _, read := range stories {
		if read == id {
			return false, nil
		}
	}
	return true, nil
}
