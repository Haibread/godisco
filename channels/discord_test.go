package channels

import (
	"errors"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"

	"github.com/Haibread/godisco/database"
	"github.com/Haibread/godisco/models"
	"github.com/bwmarrin/discordgo"
	"gorm.io/gorm"
)

const (
	testPrimary   = "10"
	testSecondary = "20"
	testCreated   = "30"
	testUser      = "5"
)

// fakeDiscord stands in for the Discord REST API: it records every request and
// answers it through respond.
type fakeDiscord struct {
	mu       sync.Mutex
	requests []string
	respond  func(r *http.Request) (status int, body string)
}

func (f *fakeDiscord) RoundTrip(r *http.Request) (*http.Response, error) {
	request := r.Method + " " + strings.TrimPrefix(r.URL.String(), discordgo.EndpointAPI)
	f.mu.Lock()
	f.requests = append(f.requests, request)
	f.mu.Unlock()

	status, body := f.respond(r)
	return &http.Response{
		StatusCode: status,
		Header:     http.Header{},
		Body:       io.NopCloser(strings.NewReader(body)),
		Request:    r,
	}, nil
}

func (f *fakeDiscord) count(request string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, r := range f.requests {
		if r == request {
			n++
		}
	}
	return n
}

// setupFakeDiscord returns a session on a guild holding one primary, whose
// template is given, and one recorded secondary named "Foo" with testUser in
// it. Requests succeed until respond is replaced.
func setupFakeDiscord(t *testing.T, template string) (*discordgo.Session, *fakeDiscord) {
	t.Helper()
	setupTestDB(t)

	fake := &fakeDiscord{respond: func(*http.Request) (int, string) {
		return http.StatusOK, `{"id":"` + testCreated + `","guild_id":"` + testGuild + `"}`
	}}
	s, err := discordgo.New("Bot test")
	if err != nil {
		t.Fatalf("new session: %v", err)
	}
	s.Client = &http.Client{Transport: fake}
	if err := s.State.GuildAdd(&discordgo.Guild{
		ID: testGuild,
		Channels: []*discordgo.Channel{
			{ID: testPrimary, GuildID: testGuild},
			{ID: testSecondary, GuildID: testGuild, Name: "Foo"},
		},
		VoiceStates: []*discordgo.VoiceState{{UserID: testUser, ChannelID: testSecondary, GuildID: testGuild}},
	}); err != nil {
		t.Fatalf("add guild: %v", err)
	}

	if err := database.DB.Create(&models.PrimaryChannel{
		ChannelID: testPrimary, GuildID: testGuild, NameTemplate: template, NameDefault: "Foo",
	}).Error; err != nil {
		t.Fatalf("seed primary: %v", err)
	}
	if err := database.DB.Create(&models.SecondaryChannel{
		ChannelID: testSecondary, GuildID: testGuild, ParentChannelID: testPrimary, CreatorID: testUser,
	}).Error; err != nil {
		t.Fatalf("seed secondary: %v", err)
	}
	t.Cleanup(func() {
		clearRenameThrottle(testSecondary)
		clearArrival(testCreated)
		clearCreatorFailure(testUser)
	})
	return s, fake
}

func setGame(t *testing.T, s *discordgo.Session, game string) {
	t.Helper()
	if err := s.State.PresenceAdd(testGuild, &discordgo.Presence{
		User:       &discordgo.User{ID: testUser},
		Activities: []*discordgo.Activity{{Name: game, Type: discordgo.ActivityTypeGame}},
	}); err != nil {
		t.Fatalf("add presence: %v", err)
	}
}

// voiceUpdate applies a move of testUser to the state, as the gateway does
// before calling the handlers, and returns the event they receive.
func voiceUpdate(t *testing.T, s *discordgo.Session, channelID string) *discordgo.VoiceStateUpdate {
	t.Helper()
	e := &discordgo.VoiceStateUpdate{VoiceState: &discordgo.VoiceState{
		UserID: testUser, ChannelID: channelID, GuildID: testGuild,
	}}
	if err := s.State.OnInterface(s, e); err != nil {
		t.Fatalf("voice state update: %v", err)
	}
	return e
}

// failRecordCreation makes every insert fail while reads keep working.
func failRecordCreation(t *testing.T) {
	t.Helper()
	if err := database.DB.Callback().Create().Before("gorm:create").Register("test:fail", func(tx *gorm.DB) {
		_ = tx.AddError(errors.New("disk full"))
	}); err != nil {
		t.Fatalf("register callback: %v", err)
	}
}
