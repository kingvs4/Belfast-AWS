package game

import (
	"encoding/json"
	"fmt"

	"github.com/ggmolly/belfast/internal/gamedata"
	"github.com/ggmolly/belfast/internal/logger"
	"github.com/ggmolly/belfast/internal/protobuf"
)

// 补丁 38 (2026-12-07, 下一窗): the reward of a chapter's first clear that no
// client table holds. The client shows an event map's "通关奖励" on its page and
// takes what the settlement (SC_40004 drop_info) says; the amounts are the
// server's, here server/chapter_clear_drops.json ({"chapters": {"<chapter id>":
// [[drop type, id, count], ...]}}), read from the wiki (see its .sources.md).
//
// A chapter's first clear is its boss's first defeat (the chapter progress
// kill_boss_count going from 0 to 1, what Chapter:isClear reads at progress 100).
// The listed drops are added to that battle's, once per commander and chapter.

var chapterClearRewards map[uint32][][3]uint32

func loadChapterClearDrops() error {
	raw, err := gamedata.ServerFile("chapter_clear_drops.json")
	if err != nil {
		return err
	}
	chapterClearRewards = map[uint32][][3]uint32{}
	if raw == nil {
		return nil
	}
	var file struct {
		Chapters map[uint32][][]uint32 `json:"chapters"`
	}
	if err := json.Unmarshal(raw, &file); err != nil {
		return fmt.Errorf("chapter_clear_drops.json: %w", err)
	}
	for id, drops := range file.Chapters {
		var list [][3]uint32
		for _, drop := range drops {
			if len(drop) != 3 || drop[0] == 0 || drop[1] == 0 || drop[2] == 0 {
				logger.WithFields("ChapterClear", logger.FieldValue("chapter", id)).Warn("chapter_clear_drops.json: a drop is not [type, id, count]")
				continue
			}
			list = append(list, [3]uint32{drop[0], drop[1], drop[2]})
		}
		if len(list) > 0 {
			chapterClearRewards[id] = list
		}
	}
	return nil
}

// addChapterClearDrops adds the first clear reward of chapter to drops.
func addChapterClearDrops(drops []*protobuf.DROPINFO, chapter uint32) []*protobuf.DROPINFO {
	for _, drop := range chapterClearRewards[chapter] {
		drops = mergeDrop(drops, drop[0], drop[1], drop[2])
	}
	return drops
}
