package msg

import (
	"testing"
	"time"
)

func TestKeysThatNameOneThingLookAlike(t *testing.T) {
	for _, p := range [][2]string{
		{"import-users", "import-users-c"},
		{"import-users", "load:prod/db/import-users"},
		{"import-users-c", "load:prod/db/import-users-c"},
		{"import-user", "import-users"},
		{"deploy:prod:api-gateway", "deploy/prod/api_gateway"},
		{"Deploy:Prod:api", "deploy-prod-api"},
		{"scheduler", "deploy:prod:scheduler"},
		{"deploy:prod", "deploy-prod"},
	} {
		if !SameLeaseThing(p[0], p[1]) || !SameLeaseThing(p[1], p[0]) {
			t.Errorf("%s and %s are taken for two things", p[0], p[1])
		}
	}
	for _, p := range [][2]string{
		{"import-users", "import-users"}, // the same key is no other spelling
		{"deploy:prod:api", "deploy:prod:web"},
		{"deploy:node-1", "deploy:node-2"},
		{"test:shard-1", "test:shard-11"},
		{"deploy:prod", "deploy:prod:api"}, // generic words only
		{"merge", "myproject:merge"},
		{"myproject:merge", "myproject:release"},
		{"api", "deploy:prod:api"}, // too short to tell
		{"scheduler", "scheduler:ui"},
		{"import-users", "waiting:import-users"},
		{"import-users", "owner:import-users"},
		{"users-import", "import-users"},
	} {
		if SameLeaseThing(p[0], p[1]) || SameLeaseThing(p[1], p[0]) {
			t.Errorf("%s and %s are taken for one thing", p[0], p[1])
		}
	}
}

func TestAlikeLeasesAreOnesOtherSessionsHold(t *testing.T) {
	now := time.Now()
	live := []Lease{
		{ID: "a1", Key: "load:prod/db/import-users", By: "lap/claude.a", At: now, Until: now.Add(time.Hour)},
		{ID: "a2", Key: "load:prod/db/import-users", By: "lap/claude.b", At: now.Add(time.Second), Until: now.Add(time.Hour)}, // not the holder
		{ID: "a3", Key: "import-users-2", By: "lap/claude.me", At: now, Until: now.Add(time.Hour)},
		{ID: "a4", Key: "deploy:prod:web", By: "lap/claude.a", At: now, Until: now.Add(time.Hour)},
	}
	got := AlikeLeases(live, "import-users", "lap/claude.me")
	if len(got) != 1 || got[0].ID != "a1" {
		t.Errorf("alike: %+v, want a1 only", got)
	}
}
