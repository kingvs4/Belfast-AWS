package admin

import (
	"net/http"
	"strconv"

	"github.com/ggmolly/belfast/internal/game"
)

// The global activity and Capsule Rerun management: which activities run for
// everybody, the rerun packages, and what a commander picked. A change is
// saved in the config tables and the running server uses it at once (see
// game/activitymanage.go); the commander's own activity editing is in
// activities.go and area_life.go. Opening or closing an activity only lists
// it or not: what it plays with (a type the server hasn't implemented, a
// task missing from the tables) is not made by it.

// registerGM registers the global activity and rerun routes.
func (server *Server) registerGM(api apiFunc) {
	api("GET /api/activities", server.handleGlobalActivities)
	api("POST /api/activities/reload", server.handleActivitiesReload)
	api("POST /api/activities/{id}/open", server.handleActivityWindow(game.ActivityOpen))
	api("POST /api/activities/{id}/close", server.handleActivityWindow(game.ActivityClose))
	api("POST /api/activities/{id}/restore", server.handleActivityWindow(game.ActivityRestore))
	api("GET /api/remasters", server.handleRemasters)
	api("POST /api/remasters/add", server.handleRemasterAdd)
	api("POST /api/remasters/{id}/edit", server.handleRemasterEdit)
	api("POST /api/remasters/{id}/remove", server.handleRemasterRemove)
	api("GET /api/commanders/{id}/remasters", server.handleCommanderRemasters)
	api("POST /api/commanders/{id}/remasters/reset", server.handleCommanderRemasterReset)
	api("POST /api/commanders/{id}/remasters/clear", server.handleCommanderRemasterClear)
}

// queryUint is the optional unsigned number of a query parameter.
func queryUint(r *http.Request, name string) (uint32, bool, error) {
	text := r.URL.Query().Get(name)
	if text == "" {
		return 0, false, nil
	}
	value, err := strconv.ParseUint(text, 10, 32)
	if err != nil {
		return 0, false, badRequest(name + ": " + err.Error())
	}
	return uint32(value), true, nil
}

// handleGlobalActivities lists the activity_template rows: ?q= a search of
// the id, name, mark and type, ?type=, ?mode= (always, stop, timer,
// newuser, other), ?open=1 the ones running, ?rerun=1 the ones in a rerun
// package, ?changed=1 the ones the back-office changed, ?offset= and
// ?limit= (100, at most 500), ?commander= what runs for that commander.
func (server *Server) handleGlobalActivities(r *http.Request) (any, error) {
	q := r.URL.Query()
	query := game.AdminActivityQuery{Search: q.Get("q"), Mode: q.Get("mode"), OpenOnly: q.Get("open") == "1", RerunOnly: q.Get("rerun") == "1", ChangedOnly: q.Get("changed") == "1"}
	switch query.Mode {
	case "", "always", "stop", "timer", "newuser", "other":
	default:
		return nil, badRequest("mode: always, stop, timer, newuser or other")
	}
	kind, ok, err := queryUint(r, "type")
	if err != nil {
		return nil, err
	}
	if ok {
		query.Type = &kind
	}
	for name, into := range map[string]*int{"offset": &query.Offset, "limit": &query.Limit} {
		value, _, err := queryUint(r, name)
		if err != nil {
			return nil, err
		}
		*into = int(value)
	}
	if query.Commander, _, err = queryUint(r, "commander"); err != nil {
		return nil, err
	}
	return server.Game.AdminActivities(r.Context(), query)
}

// handleActivityWindow opens, closes or restores the global time rule of the
// {id} activity: no body. The answer is the activity as listed and whether
// anything changed.
func (server *Server) handleActivityWindow(op string) func(*http.Request) (any, error) {
	return func(r *http.Request) (any, error) {
		id, err := pathID(r)
		if err != nil {
			return nil, err
		}
		row, changed, err := server.Game.AdminSetActivityWindow(id, op)
		if err != nil {
			return nil, err
		}
		return map[string]any{"activity": row, "changed": changed}, nil
	}
}

// handleActivitiesReload reads the activity and rerun tables again and has
// the server use them, without a restart.
func (server *Server) handleActivitiesReload(*http.Request) (any, error) {
	return server.Game.AdminReloadActivities()
}

// handleRemasters lists the rerun packages with their activities, the
// periods and how many commanders picked each package.
func (server *Server) handleRemasters(r *http.Request) (any, error) {
	return server.Game.AdminRerunConfig(r.Context())
}

type remasterBody struct {
	ID     uint32         `json:"id"`
	Name   *string        `json:"name"`
	ActIDs []uint32       `json:"act_ids"`
	Hours  map[string]int `json:"hours"`
}

// edit is the body as a change of a package.
func (body remasterBody) edit() (game.AdminRerunEdit, error) {
	edit := game.AdminRerunEdit{Name: body.Name, ActIDs: body.ActIDs}
	for key, hours := range body.Hours {
		id, err := strconv.ParseUint(key, 10, 32)
		if err != nil {
			return edit, badRequest("hours: " + key + " isn't an activity id")
		}
		if edit.Hours == nil {
			edit.Hours = map[uint32]int{}
		}
		edit.Hours[uint32(id)] = hours
	}
	return edit, nil
}

// handleRemasterAdd puts a package of the client's (1-9) into the table:
// {id, name?, act_ids?, hours?}. A package taken out comes back as it was.
func (server *Server) handleRemasterAdd(r *http.Request) (any, error) {
	var body remasterBody
	if err := readJSON(r, &body); err != nil {
		return nil, err
	}
	edit, err := body.edit()
	if err != nil {
		return nil, err
	}
	pkg, err := server.Game.AdminAddRerunPackage(r.Context(), body.ID, edit)
	if err != nil {
		return nil, err
	}
	return map[string]any{"package": pkg}, nil
}

// handleRemasterEdit changes the {id} package's name and activities:
// {name?, act_ids?, hours?}, what isn't given stays.
func (server *Server) handleRemasterEdit(r *http.Request) (any, error) {
	id, err := pathID(r)
	if err != nil {
		return nil, err
	}
	var body remasterBody
	if err := readJSON(r, &body); err != nil {
		return nil, err
	}
	if body.ID != 0 && body.ID != id {
		return nil, badRequest("id: not the path's package")
	}
	edit, err := body.edit()
	if err != nil {
		return nil, err
	}
	pkg, err := server.Game.AdminEditRerunPackage(r.Context(), id, edit)
	if err != nil {
		return nil, err
	}
	return map[string]any{"package": pkg}, nil
}

// handleRemasterRemove takes the {id} package out of the table, keeping it to
// put back: {force?} to take out one commanders picked in the open period.
func (server *Server) handleRemasterRemove(r *http.Request) (any, error) {
	id, err := pathID(r)
	if err != nil {
		return nil, err
	}
	var body struct {
		Force bool `json:"force"`
	}
	if r.ContentLength != 0 {
		if err := readJSON(r, &body); err != nil {
			return nil, err
		}
	}
	using, err := server.Game.AdminRemoveRerunPackage(r.Context(), id, body.Force)
	if err != nil {
		return nil, err
	}
	return map[string]any{"removed": id, "picks_now": using}, nil
}

// handleCommanderRemasters is what the {id} commander picked.
func (server *Server) handleCommanderRemasters(r *http.Request) (any, error) {
	commander, err := server.commander(r)
	if err != nil {
		return nil, err
	}
	return server.Game.AdminCommanderReruns(r.Context(), commander.ID)
}

// handleCommanderRemasterReset gives up the {id} commander's pick of the open
// period (no body). The other picks stay, the commander playing isn't kicked.
func (server *Server) handleCommanderRemasterReset(r *http.Request) (any, error) {
	commander, err := server.commander(r)
	if err != nil {
		return nil, err
	}
	change, err := server.Game.AdminAbandonRerun(r.Context(), commander.ID)
	if err != nil {
		return nil, err
	}
	return map[string]any{"kicked": false, "change": change}, nil
}

// handleCommanderRemasterClear deletes every rerun pick of the {id}
// commander: {confirm: "clear-all"}.
func (server *Server) handleCommanderRemasterClear(r *http.Request) (any, error) {
	commander, err := server.commander(r)
	if err != nil {
		return nil, err
	}
	var body struct {
		Confirm string `json:"confirm"`
	}
	if r.ContentLength != 0 {
		if err := readJSON(r, &body); err != nil {
			return nil, err
		}
	}
	if body.Confirm != "clear-all" {
		return nil, badRequest(`this deletes the whole rerun history: send {"confirm":"clear-all"}`)
	}
	change, err := server.Game.AdminClearRerunHistory(r.Context(), commander.ID)
	if err != nil {
		return nil, err
	}
	return map[string]any{"kicked": false, "change": change}, nil
}
