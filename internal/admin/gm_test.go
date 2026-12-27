package admin

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ggmolly/belfast/internal/db"
	"github.com/ggmolly/belfast/internal/game"
	"github.com/ggmolly/belfast/internal/gamedata"
	"github.com/ggmolly/belfast/internal/region"
)

// gmAPI is the global activity and rerun routes served as the back-office
// serves them (behind authed, no password), over a temporary data dir with
// the three activity tables and a temporary database. $BELFAST_DATA is the
// data the tables are copied from; nothing writes to it.
type gmAPI struct {
	t      *testing.T
	server *httptest.Server
	store  *db.Store
	dir    string
}

func timerJSON(start, end time.Time) string {
	clock := func(at time.Time) string {
		at = at.In(gamedata.Zone())
		return fmt.Sprintf("[[%d,%d,%d],[%d,%d,%d]]", at.Year(), int(at.Month()), at.Day(), at.Hour(), at.Minute(), at.Second())
	}
	return `["timer",` + clock(start) + `,` + clock(end) + `]`
}

func newGMAPI(t *testing.T) *gmAPI {
	t.Helper()
	real := gamedata.Dir()
	if _, err := os.Stat(filepath.Join(real, "CN", "ShareCfg", "activity_template.json")); err != nil {
		t.Fatalf("the CN data (set BELFAST_DATA): %v", err)
	}
	if err := region.Set("CN"); err != nil {
		t.Fatal(err)
	}
	// the game data of the real tables first (the commander writes need it),
	// then the activity tables of the temporary dir
	if err := game.LoadGameData(); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "CN", "ShareCfg"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"activity_template", "activity_re"} {
		data, err := os.ReadFile(filepath.Join(real, "CN", "ShareCfg", name+".json"))
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "CN", "ShareCfg", name+".json"), data, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	now := time.Now()
	timers := fmt.Sprintf(`{"1":{"id":1,"is_maintain":1,"timer":%s},"2":{"id":2,"is_maintain":1,"timer":%s}}`,
		timerJSON(now.AddDate(0, -2, 0), now.AddDate(0, -1, 0)), timerJSON(now.Add(-24*time.Hour), now.Add(24*time.Hour)))
	if err := os.WriteFile(filepath.Join(dir, "CN", "ShareCfg", "activity_re_timer.json"), []byte(timers), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("BELFAST_DATA", dir)
	store, err := db.Open(filepath.Join(t.TempDir(), "synthetic-only.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	g := &game.Game{DB: store}
	if _, err := g.AdminReloadActivities(); err != nil {
		t.Fatal(err)
	}
	server := &Server{Game: g, Store: store}
	mux := http.NewServeMux()
	server.registerAreas(func(pattern string, handler func(*http.Request) (any, error)) {
		mux.HandleFunc(pattern, server.authed(handler))
	})
	api := &gmAPI{t: t, server: httptest.NewServer(mux), store: store, dir: dir}
	t.Cleanup(api.server.Close)
	return api
}

// call sends a request and decodes the JSON answer.
func (api *gmAPI) call(method, path string, body any) (int, map[string]any) {
	api.t.Helper()
	var reader io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			api.t.Fatal(err)
		}
		reader = bytes.NewReader(raw)
	}
	request, err := http.NewRequest(method, api.server.URL+path, reader)
	if err != nil {
		api.t.Fatal(err)
	}
	if body != nil {
		request.Header.Set("Content-Type", "application/json")
	}
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		api.t.Fatal(err)
	}
	defer response.Body.Close()
	var answer map[string]any
	if err := json.NewDecoder(response.Body).Decode(&answer); err != nil {
		api.t.Fatalf("%s %s: answer isn't JSON: %v", method, path, err)
	}
	return response.StatusCode, answer
}

func (api *gmAPI) expect(want int, method, path string, body any) map[string]any {
	api.t.Helper()
	status, answer := api.call(method, path, body)
	if status != want {
		api.t.Fatalf("%s %s: status %d, want %d: %v", method, path, status, want, answer)
	}
	return answer
}

// firstActivity is the first activity of a mode that no rerun package has.
func (api *gmAPI) firstActivity(mode string) uint32 {
	api.t.Helper()
	list := api.expect(200, "GET", "/api/activities?mode="+mode+"&limit=500", nil)
	reruns := api.expect(200, "GET", "/api/activities?rerun=1&limit=500", nil)
	inRerun := map[float64]bool{}
	for _, row := range reruns["items"].([]any) {
		inRerun[row.(map[string]any)["id"].(float64)] = true
	}
	for _, row := range list["items"].([]any) {
		item := row.(map[string]any)
		if id := item["id"].(float64); !inRerun[id] && item["note"] == "" {
			return uint32(id)
		}
	}
	api.t.Fatalf("no %s activity", mode)
	return 0
}

func TestGlobalActivityAPI(t *testing.T) {
	api := newGMAPI(t)
	list := api.expect(200, "GET", "/api/activities?limit=3", nil)
	if len(list["items"].([]any)) != 3 || list["total"].(float64) < 1000 || list["all"] != list["total"] || len(list["types"].([]any)) == 0 {
		t.Fatalf("list: %v", list)
	}
	if got := api.expect(200, "GET", "/api/activities?q=nothingcalledthis", nil); got["total"].(float64) != 0 || len(got["items"].([]any)) != 0 {
		t.Errorf("an empty search: %v", got)
	}
	if status, answer := api.call("GET", "/api/activities?mode=sometimes", nil); status != 400 || answer["error"] == nil {
		t.Errorf("a mode nobody knows: %d %v", status, answer)
	}
	if status, _ := api.call("GET", "/api/activities?type=x", nil); status != 400 {
		t.Errorf("a type that isn't a number: %d", status)
	}

	id := api.firstActivity("stop")
	path := fmt.Sprintf("/api/activities/%d/", id)
	opened := api.expect(200, "POST", path+"open", nil)
	row := opened["activity"].(map[string]any)
	if opened["changed"] != true || row["mode"] != "always" || row["overridden"] != true || row["original"] != `"stop"` || row["open"] != true {
		t.Fatalf("open: %v", opened)
	}
	if again := api.expect(200, "POST", path+"open", nil); again["changed"] != false {
		t.Errorf("opening an open one: %v", again)
	}
	changed := api.expect(200, "GET", "/api/activities?changed=1", nil)
	if changed["total"].(float64) != 1 || changed["changed"].(float64) != 1 {
		t.Errorf("changed filter: %v", changed)
	}
	closed := api.expect(200, "POST", path+"close", nil)
	if closed["activity"].(map[string]any)["mode"] != "stop" || closed["activity"].(map[string]any)["overridden"] != true {
		t.Errorf("close: %v", closed)
	}
	restored := api.expect(200, "POST", path+"restore", nil)
	if restored["activity"].(map[string]any)["overridden"] != false || restored["changed"] != true {
		t.Errorf("restore: %v", restored)
	}
	if status, answer := api.call("POST", path+"restore", nil); status != 400 || !strings.Contains(fmt.Sprint(answer["error"]), "无需恢复") {
		t.Errorf("restore of an unchanged one: %d %v", status, answer)
	}
	if status, _ := api.call("POST", "/api/activities/4294967295/open", nil); status != 404 {
		t.Errorf("an activity nobody has: %d", status)
	}
	if status, _ := api.call("POST", "/api/activities/abc/open", nil); status != 400 {
		t.Errorf("a bad id: %d", status)
	}
	newcomer := api.firstActivity("newuser")
	if status, answer := api.call("POST", fmt.Sprintf("/api/activities/%d/open", newcomer), nil); status != 400 || !strings.Contains(fmt.Sprint(answer["error"]), "newuser") {
		t.Errorf("opening a newuser window: %d %v", status, answer)
	}
	// a body that isn't JSON is turned down by the back-office's own guard
	request, _ := http.NewRequest("POST", api.server.URL+path+"open", strings.NewReader("x=1"))
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	if response, err := http.DefaultClient.Do(request); err != nil || response.StatusCode != http.StatusUnsupportedMediaType {
		t.Errorf("a form post: %v %v", response, err)
	}

	// a hand edit of the file, then the reload: the server takes it
	table := filepath.Join(api.dir, "CN", "ShareCfg", "activity_template.json")
	data, err := os.ReadFile(table)
	if err != nil {
		t.Fatal(err)
	}
	text := string(data)
	at := strings.Index(text, fmt.Sprintf(`"%d":{`, id))
	time := strings.Index(text[at:], `"time":"stop"`)
	if at < 0 || time < 0 {
		t.Fatal("the row to edit isn't there")
	}
	text = text[:at+time] + `"time":"always"` + text[at+time+len(`"time":"stop"`):]
	if err := os.WriteFile(table, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
	if row := api.expect(200, "GET", fmt.Sprintf("/api/activities?q=%d", id), nil)["items"].([]any)[0].(map[string]any); row["id"].(float64) == float64(id) && row["open"] == true {
		t.Fatal("the file edit was taken before the reload")
	}
	reload := api.expect(200, "POST", "/api/activities/reload", nil)
	if reload["activities"].(float64) < 1000 || reload["packages"].(float64) != 9 || reload["changed_windows"].(float64) != 1 {
		t.Errorf("reload: %v", reload)
	}
	var found map[string]any
	for _, row := range api.expect(200, "GET", fmt.Sprintf("/api/activities?q=%d", id), nil)["items"].([]any) {
		if row.(map[string]any)["id"].(float64) == float64(id) {
			found = row.(map[string]any)
		}
	}
	if found == nil || found["open"] != true || found["mode"] != "always" {
		t.Errorf("after the reload: %v", found)
	}
	// and a table that doesn't read leaves it as it was
	if err := os.WriteFile(table, []byte(`{"1":`), 0o644); err != nil {
		t.Fatal(err)
	}
	if status, answer := api.call("POST", "/api/activities/reload", nil); status == 200 {
		t.Errorf("a broken table was reloaded: %v", answer)
	}
	if again := api.expect(200, "GET", "/api/activities?limit=1", nil); again["all"].(float64) < 1000 {
		t.Errorf("the running config was lost: %v", again)
	}
}
func TestRerunAPI(t *testing.T) {
	api := newGMAPI(t)
	config := api.expect(200, "GET", "/api/remasters", nil)
	packages := config["packages"].([]any)
	if config["enabled"] != true || len(packages) != 9 || config["open_timer"].(float64) != 2 || len(config["timers"].([]any)) != 2 || config["client_packages"].(float64) != 9 {
		t.Fatalf("remasters: %v", config)
	}
	// the 9th package (the Helena event) stays
	last := packages[8].(map[string]any)
	if last["id"].(float64) != 9 || last["name"] == "" || len(last["acts"].([]any)) != 19 {
		t.Errorf("package 9: %v", last)
	}

	removed := api.expect(200, "POST", "/api/remasters/3/remove", nil)
	if removed["removed"].(float64) != 3 {
		t.Errorf("remove: %v", removed)
	}
	if after := api.expect(200, "GET", "/api/remasters", nil); !hasRemoved(after, 3) {
		t.Error("the removed package isn't listed to put back")
	}
	added := api.expect(200, "POST", "/api/remasters/add", map[string]any{"id": 3})
	if added["package"].(map[string]any)["removed"] != false {
		t.Errorf("put back: %v", added)
	}
	if status, answer := api.call("POST", "/api/remasters/add", map[string]any{"id": 10}); status != 400 || !strings.Contains(fmt.Sprint(answer["error"]), "客户端") {
		t.Errorf("a package the client hasn't: %d %v", status, answer)
	}
	if status, _ := api.call("POST", "/api/remasters/add", map[string]any{"id": 3, "bogus": 1}); status != 400 {
		t.Errorf("an unknown field: %d", status)
	}
	if status, _ := api.call("POST", "/api/remasters/9/edit", map[string]any{"act_ids": []int{4294967295}}); status != 400 {
		t.Errorf("an activity nobody has: %d", status)
	}
	if status, _ := api.call("POST", "/api/remasters/99/remove", nil); status != 404 {
		t.Errorf("a package nobody has: %d", status)
	}
	edited := api.expect(200, "POST", "/api/remasters/9/edit", map[string]any{"name": "改名测试"})
	if edited["package"].(map[string]any)["name"] != "改名测试" {
		t.Errorf("edit: %v", edited)
	}
	if status, _ := api.call("POST", "/api/remasters/9/edit", map[string]any{"hours": map[string]int{"x": 1}}); status != 400 {
		t.Errorf("hours of a bad key: %d", status)
	}

	// one commander
	ctx := context.Background()
	player, err := api.store.CreateCommander(ctx, db.CreateCommanderParams{AccountID: 51001, Name: "ApiTest", StarterShip: 101171, RegisteredAt: 1})
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	for _, row := range []db.ActivateRemasterParams{
		{CommanderID: player.ID, RemasterID: 5, TimerID: 1, ActivatedAt: now.AddDate(0, -2, 0).Unix()},
		{CommanderID: player.ID, RemasterID: 2, TimerID: 2, ActivatedAt: now.Add(-time.Hour).Unix()},
	} {
		if err := api.store.ActivateRemaster(ctx, row); err != nil {
			t.Fatal(err)
		}
	}
	path := fmt.Sprintf("/api/commanders/%d/remasters", player.ID)
	view := api.expect(200, "GET", path, nil)
	if view["current"].(map[string]any)["remaster_id"].(float64) != 2 || len(view["picks"].([]any)) != 2 || view["open_timer"].(float64) != 2 {
		t.Fatalf("the commander's picks: %v", view)
	}
	if status, _ := api.call("POST", fmt.Sprintf("/api/remasters/%d/remove", 2), nil); status != 400 {
		t.Errorf("removing a package a commander picked: %d", status)
	}
	if status, _ := api.call("POST", path+"/clear", map[string]any{}); status != 400 {
		t.Errorf("clearing without the confirmation: %d", status)
	}
	reset := api.expect(200, "POST", path+"/reset", nil)
	change := reset["change"].(map[string]any)
	if reset["kicked"] != false || change["remaster_id"].(float64) != 2 || change["removed"].(float64) != 1 {
		t.Errorf("reset: %v", reset)
	}
	if after := api.expect(200, "GET", path, nil); after["current"] != nil || len(after["picks"].([]any)) != 1 {
		t.Errorf("after the reset: %v", after)
	}
	if status, _ := api.call("POST", path+"/reset", nil); status != 400 {
		t.Errorf("a second reset: %d", status)
	}
	cleared := api.expect(200, "POST", path+"/clear", map[string]any{"confirm": "clear-all"})
	if cleared["change"].(map[string]any)["removed"].(float64) != 1 {
		t.Errorf("clear: %v", cleared)
	}
	if status, _ := api.call("GET", "/api/commanders/987654/remasters", nil); status != 404 {
		t.Errorf("a commander nobody has: %d", status)
	}
	if status, _ := api.call("POST", "/api/commanders/987654/remasters/reset", nil); status != 404 {
		t.Errorf("reset of a commander nobody has: %d", status)
	}
}

func hasRemoved(config map[string]any, id float64) bool {
	for _, row := range config["packages"].([]any) {
		pkg := row.(map[string]any)
		if pkg["id"].(float64) == id && pkg["removed"] == true {
			return true
		}
	}
	return false
}

// TestGMRoutesDontClash registers the areas the way Run does: a pattern that
// clashes with another panics.
func TestGMRoutesDontClash(t *testing.T) {
	mux := http.NewServeMux()
	server := &Server{}
	var patterns []string
	server.registerAreas(func(pattern string, handler func(*http.Request) (any, error)) {
		patterns = append(patterns, pattern)
		mux.HandleFunc(pattern, server.authed(handler))
	})
	for _, want := range []string{"GET /api/activities", "POST /api/activities/{id}/open", "POST /api/remasters/{id}/remove", "POST /api/commanders/{id}/remasters/reset"} {
		found := false
		for _, pattern := range patterns {
			found = found || pattern == want
		}
		if !found {
			t.Errorf("%s isn't registered", want)
		}
	}
}
