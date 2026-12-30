package channels

import (
	"net/http"
	"sync"
	"testing"
	"time"

	"github.com/bwmarrin/discordgo"
)

const (
	renameRequest = "PATCH channels/" + testSecondary
	userRequest   = "GET users/" + testUser
)

// expireThrottle makes the last rename of testSecondary old enough for another.
func expireThrottle() {
	lastRenameMu.Lock()
	defer lastRenameMu.Unlock()
	lastRenameTimes[testSecondary] = time.Now().Add(-renameInterval)
}

func TestRename_UnchangedNameLeavesThrottleFree(t *testing.T) {
	s, fake := setupFakeDiscord(t, "{{.GameName}}")

	renameAllSecondaryChannels(s)
	if got := fake.count(renameRequest); got != 0 {
		t.Fatalf("renames after a sweep that changes no name = %d, want 0", got)
	}

	setGame(t, s, "Chess")
	renameSecondaryIfDue(s, testSecondary)
	if got := fake.count(renameRequest); got != 1 {
		t.Errorf("renames after a game change = %d, want 1", got)
	}
}

func TestRename_ThrottledAfterRename(t *testing.T) {
	s, fake := setupFakeDiscord(t, "{{.GameName}}")

	setGame(t, s, "Chess")
	renameSecondaryIfDue(s, testSecondary)
	setGame(t, s, "Go")
	renameSecondaryIfDue(s, testSecondary)
	if got := fake.count(renameRequest); got != 1 {
		t.Fatalf("renames within the throttle = %d, want 1", got)
	}

	expireThrottle()
	renameAllSecondaryChannels(s)
	if got := fake.count(renameRequest); got != 2 {
		t.Errorf("renames once the throttle expired = %d, want 2", got)
	}
}

func TestRename_FailureIsThrottled(t *testing.T) {
	for name, status := range map[string]int{
		"forbidden":    http.StatusForbidden,
		"rate limited": http.StatusTooManyRequests,
	} {
		t.Run(name, func(t *testing.T) {
			s, fake := setupFakeDiscord(t, "{{.GameName}}")
			fake.respond = func(*http.Request) (int, string) {
				if fake.count(renameRequest) > 1 {
					return http.StatusOK, `{}`
				}
				return status, `{"retry_after":0.01}`
			}
			setGame(t, s, "Chess")

			renameAllSecondaryChannels(s)
			renameAllSecondaryChannels(s)

			if got := fake.count(renameRequest); got != 1 {
				t.Errorf("rename attempts = %d, want 1", got)
			}
		})
	}
}

func TestRename_ConcurrentCallsRenameOnce(t *testing.T) {
	s, fake := setupFakeDiscord(t, "{{.GameName}}")
	setGame(t, s, "Chess")

	var wg sync.WaitGroup
	for range 20 {
		wg.Go(func() { renameSecondaryIfDue(s, testSecondary) })
	}
	wg.Wait()

	if got := fake.count(renameRequest); got != 1 {
		t.Errorf("renames = %d, want 1", got)
	}
}

func TestRename_CreatorNameIsFetchedOnce(t *testing.T) {
	s, fake := setupFakeDiscord(t, "{{.CreatorName}}")
	fake.respond = func(*http.Request) (int, string) {
		return http.StatusOK, `{"id":"` + testUser + `","username":"Foo"}`
	}

	renameAllSecondaryChannels(s)
	renameAllSecondaryChannels(s)

	if got := fake.count(userRequest); got != 1 {
		t.Errorf("user requests over two sweeps = %d, want 1", got)
	}
}

func TestRename_CreatorNameComesFromState(t *testing.T) {
	s, fake := setupFakeDiscord(t, "{{.CreatorName}}")
	if err := s.State.MemberAdd(&discordgo.Member{
		GuildID: testGuild, User: &discordgo.User{ID: testUser, Username: "Foo"},
	}); err != nil {
		t.Fatalf("add member: %v", err)
	}

	renameAllSecondaryChannels(s)

	if len(fake.requests) != 0 {
		t.Errorf("requests = %v, want none", fake.requests)
	}
}

func TestRename_EmptyChannelIsSkipped(t *testing.T) {
	s, fake := setupFakeDiscord(t, "{{.GameName}} ({{.PartySize}})")
	voiceUpdate(t, s, "")

	renameAllSecondaryChannels(s)

	if got := fake.count(renameRequest); got != 0 {
		t.Errorf("renames of an empty channel = %d, want 0", got)
	}
}

func TestRename_GuildMissingFromStateIsSkipped(t *testing.T) {
	s, fake := setupFakeDiscord(t, "{{.GameName}}")
	if err := s.State.GuildRemove(&discordgo.Guild{ID: testGuild}); err != nil {
		t.Fatalf("remove guild: %v", err)
	}

	renameAllSecondaryChannels(s)

	if got := fake.count(renameRequest); got != 0 {
		t.Errorf("renames without the guild in the state = %d, want 0", got)
	}
}

func TestRename_PrimaryDeletedByHand(t *testing.T) {
	s, fake := setupFakeDiscord(t, "{{.GameName}}")
	if err := s.State.ChannelRemove(&discordgo.Channel{ID: testPrimary, GuildID: testGuild}); err != nil {
		t.Fatalf("remove primary: %v", err)
	}
	setGame(t, s, "Chess")

	renameAllSecondaryChannels(s)

	if got := fake.count(renameRequest); got != 1 {
		t.Errorf("renames = %d, want 1: the template is in the database", got)
	}
}

func TestRename_FailedCreatorRequestIsSpacedOut(t *testing.T) {
	s, fake := setupFakeDiscord(t, "{{.CreatorName}}")
	fake.respond = func(*http.Request) (int, string) { return http.StatusInternalServerError, `{}` }

	renameAllSecondaryChannels(s)
	renameAllSecondaryChannels(s)

	if got := fake.count(userRequest); got != 1 {
		t.Errorf("user requests over two sweeps = %d, want 1", got)
	}
	if got := fake.count(renameRequest); got != 0 {
		t.Errorf("renames without the creator's name = %d, want 0", got)
	}

	creatorFailuresMu.Lock()
	creatorFailures[testUser] = time.Now().Add(-creatorRetryInterval)
	creatorFailuresMu.Unlock()
	renameAllSecondaryChannels(s)
	if got := fake.count(userRequest); got != 2 {
		t.Errorf("user requests once the retry is due = %d, want 2", got)
	}
}
