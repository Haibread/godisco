package channels

import (
	"net/http"
	"testing"
	"time"

	"github.com/Haibread/godisco/database"
	"github.com/Haibread/godisco/models"
	"github.com/bwmarrin/discordgo"
)

const (
	moveRequest            = "PATCH guilds/" + testGuild + "/members/" + testUser
	deleteCreatedRequest   = "DELETE channels/" + testCreated
	deleteSecondaryRequest = "DELETE channels/" + testSecondary
)

// failRequest answers request with status and body, and lets the others succeed.
func failRequest(fake *fakeDiscord, method string, status int, body string) {
	succeed := fake.respond
	fake.respond = func(r *http.Request) (int, string) {
		if r.Method == method {
			return status, body
		}
		return succeed(r)
	}
}

func TestJoinPrimary_MovesUserToNewSecondary(t *testing.T) {
	s, fake := setupFakeDiscord(t, "")

	userJoined(s, voiceUpdate(t, s, testPrimary))

	if fake.count(moveRequest) != 1 || fake.count(deleteCreatedRequest) != 0 {
		t.Errorf("requests = %v, want one move and no delete", fake.requests)
	}
	if !hasSecondary(t, testCreated) {
		t.Error("the new secondary should be recorded")
	}
}

func TestJoinPrimary_FailedMoveRemovesSecondary(t *testing.T) {
	s, fake := setupFakeDiscord(t, "")
	failRequest(fake, http.MethodPatch, http.StatusBadRequest, `{"code":40032}`)

	userJoined(s, voiceUpdate(t, s, testPrimary))

	if got := fake.count(deleteCreatedRequest); got != 1 {
		t.Errorf("deletes of the empty secondary = %d, want 1", got)
	}
	if hasSecondary(t, testCreated) {
		t.Error("record of the deleted secondary should be dropped")
	}
}

func TestJoinPrimary_FailedMoveKeepsOccupiedSecondary(t *testing.T) {
	s, fake := setupFakeDiscord(t, "")
	succeed := fake.respond
	fake.respond = func(r *http.Request) (int, string) {
		if r.Method == http.MethodPatch {
			voiceUpdate(t, s, testCreated)
			return http.StatusInternalServerError, `{}`
		}
		return succeed(r)
	}

	userJoined(s, voiceUpdate(t, s, testPrimary))

	if fake.count(deleteCreatedRequest) != 0 || !hasSecondary(t, testCreated) {
		t.Error("a secondary someone is in should be kept")
	}
}

func TestJoinPrimary_UnrecordedSecondaryIsDeleted(t *testing.T) {
	s, fake := setupFakeDiscord(t, "")
	failRecordCreation(t)

	userJoined(s, voiceUpdate(t, s, testPrimary))

	if fake.count(deleteCreatedRequest) != 1 || fake.count(moveRequest) != 0 {
		t.Errorf("requests = %v, want one delete and no move", fake.requests)
	}
}

func TestCreatePrimaryChannel_UnrecordedChannelIsDeleted(t *testing.T) {
	s, fake := setupFakeDiscord(t, "")
	failRecordCreation(t)

	if _, err := CreatePrimaryChannel(s, testGuild, "", "Foo"); err == nil {
		t.Error("want an error when the primary cannot be recorded")
	}
	if got := fake.count(deleteCreatedRequest); got != 1 {
		t.Errorf("deletes of the unrecorded primary = %d, want 1", got)
	}
}

func TestLeaveSecondary_RecordFollowsDiscord(t *testing.T) {
	cases := map[string]struct {
		status     int
		body       string
		wantRecord bool
	}{
		"deleted":         {http.StatusOK, `{}`, false},
		"unknown channel": {http.StatusNotFound, `{"code":10003}`, false},
		"refused":         {http.StatusForbidden, `{"code":50013}`, true},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			s, fake := setupFakeDiscord(t, "")
			failRequest(fake, http.MethodDelete, tc.status, tc.body)

			userMoved(s, voiceUpdate(t, s, ""))

			if got := fake.count(deleteSecondaryRequest); got != 1 {
				t.Errorf("deletes = %d, want 1", got)
			}
			if got := hasSecondary(t, testSecondary); got != tc.wantRecord {
				t.Errorf("record kept = %t, want %t", got, tc.wantRecord)
			}
		})
	}
}

func TestLeaveSecondaryForPrimary_FailedCreationStillDeletesOldChannel(t *testing.T) {
	s, fake := setupFakeDiscord(t, "")
	succeed := fake.respond
	fake.respond = func(r *http.Request) (int, string) {
		if r.Method == http.MethodDelete {
			return succeed(r)
		}
		return http.StatusInternalServerError, `{}`
	}

	userMoved(s, voiceUpdate(t, s, testPrimary))

	if fake.count(deleteSecondaryRequest) != 1 || hasSecondary(t, testSecondary) {
		t.Error("the emptied secondary should be deleted along with its record")
	}
}

// Run with -race: the gateway goroutine writes the state the handlers read.
func TestStateReads_DoNotRaceWithGateway(t *testing.T) {
	s, _ := setupFakeDiscord(t, "{{.GameName}}")
	if err := database.DB.Unscoped().Where("1 = 1").Delete(&models.SecondaryChannel{}).Error; err != nil {
		t.Fatalf("clear secondaries: %v", err)
	}

	done := make(chan struct{})
	go func() {
		defer close(done)
		for i := range 200 {
			voiceUpdate(t, s, []string{"", testSecondary}[i%2])
			setGame(t, s, []string{"Chess", "Go"}[i%2])
			_ = s.State.ChannelAdd(&discordgo.Channel{ID: testSecondary, GuildID: testGuild, Name: "Bar"})
			time.Sleep(10 * time.Microsecond)
		}
	}()

	for {
		select {
		case <-done:
			return
		default:
			isChannelEmpty(s, testGuild, testSecondary)
			if _, err := getMainActivity(s, &discordgo.Channel{ID: testSecondary, GuildID: testGuild}); err != nil {
				t.Errorf("main activity: %v", err)
			}
			PresenceUpdate(s, &discordgo.PresenceUpdate{
				GuildID:  testGuild,
				Presence: discordgo.Presence{User: &discordgo.User{ID: testUser}},
			})
		}
	}
}
