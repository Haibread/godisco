package commands

import (
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/bwmarrin/discordgo"
)

type recorder struct{ bodies []string }

func (r *recorder) RoundTrip(req *http.Request) (*http.Response, error) {
	body, err := io.ReadAll(req.Body)
	if err != nil {
		return nil, err
	}
	r.bodies = append(r.bodies, string(body))
	return &http.Response{StatusCode: http.StatusNoContent, Body: http.NoBody, Request: req}, nil
}

func TestOutsideGuild(t *testing.T) {
	interactions := map[string]*discordgo.Interaction{
		"direct message": {User: &discordgo.User{ID: "5"}},
		"no member":      {GuildID: "1"},
		"no guild":       {Member: &discordgo.Member{Permissions: discordgo.PermissionManageChannels}},
	}
	handlers := []struct {
		name    string
		command string
		kind    discordgo.InteractionType
		handler func(*discordgo.Session, *discordgo.InteractionCreate)
		want    []string
	}{
		{"create", "create-primary", discordgo.InteractionApplicationCommand,
			commandHandlers["create-primary"], []string{guildOnlyMessage, `"flags":64`}},
		{"list", "list-primaries", discordgo.InteractionApplicationCommand,
			commandHandlers["list-primaries"], []string{guildOnlyMessage, `"flags":64`}},
		{"delete", "delete-primary", discordgo.InteractionApplicationCommand,
			commandHandlers["delete-primary"], []string{guildOnlyMessage, `"flags":64`}},
		{"autocomplete", "create-primary", discordgo.InteractionApplicationCommandAutocomplete,
			autocompleteHandlers["create-primary"], []string{`"type":8`}},
	}

	for where, interaction := range interactions {
		for _, h := range handlers {
			t.Run(h.name+"/"+where, func(t *testing.T) {
				s, err := discordgo.New("Bot test")
				if err != nil {
					t.Fatal(err)
				}
				rec := &recorder{}
				s.Client = &http.Client{Transport: rec}
				i := *interaction
				i.Type = h.kind
				i.Data = discordgo.ApplicationCommandInteractionData{
					Name: h.command,
					Options: []*discordgo.ApplicationCommandInteractionDataOption{
						{Name: "template", Value: "", Focused: true},
					},
				}

				h.handler(s, &discordgo.InteractionCreate{Interaction: &i})

				if len(rec.bodies) != 1 {
					t.Fatalf("got %d responses, want 1: %q", len(rec.bodies), rec.bodies)
				}
				for _, want := range h.want {
					if !strings.Contains(rec.bodies[0], want) {
						t.Errorf("response %s does not contain %s", rec.bodies[0], want)
					}
				}
				if strings.Contains(rec.bodies[0], "{{") {
					t.Errorf("response offers templates outside a server: %s", rec.bodies[0])
				}
			})
		}
	}
}

func TestCommandAvailability(t *testing.T) {
	tests := map[string]struct {
		guildOnly   bool
		permissions int64
	}{
		"ping":           {},
		"help":           {},
		"create-primary": {guildOnly: true, permissions: discordgo.PermissionManageChannels},
		"list-primaries": {guildOnly: true},
		"delete-primary": {guildOnly: true, permissions: discordgo.PermissionManageChannels},
	}
	if len(botCommands) != len(tests) {
		t.Fatalf("got %d commands, want %d", len(botCommands), len(tests))
	}
	for _, c := range botCommands {
		t.Run(c.Name, func(t *testing.T) {
			want, ok := tests[c.Name]
			if !ok {
				t.Fatal("unexpected command")
			}
			guildOnly := c.Contexts != nil && len(*c.Contexts) == 1 &&
				(*c.Contexts)[0] == discordgo.InteractionContextGuild
			if guildOnly != want.guildOnly {
				t.Errorf("guild only = %v, want %v", guildOnly, want.guildOnly)
			}
			var permissions int64
			if c.DefaultMemberPermissions != nil {
				permissions = *c.DefaultMemberPermissions
			}
			if permissions != want.permissions {
				t.Errorf("default permissions = %d, want %d", permissions, want.permissions)
			}
		})
	}
}
