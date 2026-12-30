package channels

import (
	"bytes"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"sync"
	"text/template"
	"time"

	"github.com/Haibread/godisco/database"
	"github.com/Haibread/godisco/models"
	"github.com/bwmarrin/discordgo"
	"go.uber.org/zap"
	"gorm.io/gorm"
)

type ChanneltoRename struct {
	PrimaryChannel   *discordgo.Channel
	SecondaryChannel *discordgo.Channel
	Creator          string
	Rank             int
	Template         string
	templateVars     templateVars
	Logger           *zap.SugaredLogger
	Session          *discordgo.Session
}

type templateVars struct {
	Icao        string
	Number      string //rank (position from other secondaries channel)
	GameName    string //game activity name
	PartySize   string
	CreatorName string
}

var icao = [26]string{"Alfa", "Bravo", "Charlie", "Delta", "Echo", "Foxtrot", "Golf", "Hotel", "India", "Juliett", "Kilo", "Lima", "Mike", "November", "Oscar", "Papa", "Quebec", "Romeo", "Sierra", "Tango", "Uniform", "Victor", "Whiskey", "X-ray", "Yankee", "Zulu"}

// TemplateHelp documents the fields available to channel-name templates. It
// is rendered inside a Discord embed by the /help command, so it uses a
// markdown code block for monospace alignment.
const TemplateHelp = "```\n" +
	"{{.Icao}}        NATO phonetic word for the channel rank\n" +
	"{{.Number}}      channel rank among siblings of the same primary\n" +
	"{{.GameName}}    most common active game in the channel\n" +
	"{{.PartySize}}   number of users currently in the channel\n" +
	"{{.CreatorName}} username of the channel creator\n" +
	"```"

// errNameUnavailable means a channel's name can't be computed for now, which is
// expected and resolves by itself.
var errNameUnavailable = errors.New("name unavailable for now")

// creatorRetryInterval spaces out the requests for a username Discord failed to
// give, which every sweep would otherwise repeat for every channel.
const creatorRetryInterval = 5 * time.Minute

var (
	creatorFailures   = make(map[string]time.Time)
	creatorFailuresMu sync.Mutex
)

func creatorRetryDue(userID string) bool {
	creatorFailuresMu.Lock()
	defer creatorFailuresMu.Unlock()
	last, failed := creatorFailures[userID]
	return !failed || time.Since(last) >= creatorRetryInterval
}

func recordCreatorFailure(userID string) {
	creatorFailuresMu.Lock()
	defer creatorFailuresMu.Unlock()
	creatorFailures[userID] = time.Now()
}

func clearCreatorFailure(userID string) {
	creatorFailuresMu.Lock()
	defer creatorFailuresMu.Unlock()
	delete(creatorFailures, userID)
}

// getNamefromTemplate renders the template. A value that can't be resolved gets
// a placeholder in a new channel's name, but is an error for an existing one,
// whose current name is better than a placeholder.
func (c ChanneltoRename) getNamefromTemplate() (string, error) {
	vars := neededVariables(c.Template)
	for _, v := range vars {
		switch strings.ToLower(v) {
		case "icao":
			c.templateVars.Icao = getICAO(c.Rank - 1)
		case "number":
			c.templateVars.Number = fmt.Sprintf("%d", c.Rank)
		case "gamename":
			game, err := c.resolveGameName()
			if err != nil {
				if c.SecondaryChannel != nil {
					return "", fmt.Errorf("resolve game name: %w", err)
				}
				log.Errorw("resolve game name", "error", err)
				game = "Game Unknown"
			}
			c.templateVars.GameName = game
		case "partysize":
			c.templateVars.PartySize = c.resolvePartySize()
		case "creatorname":
			name, err := c.resolveCreatorName()
			if err != nil {
				if c.SecondaryChannel != nil {
					return "", fmt.Errorf("fetch creator user %s: %w", c.Creator, err)
				}
				log.Errorw("fetch creator user", "user_id", c.Creator, "error", err)
				name = "Unknown"
			}
			c.templateVars.CreatorName = name
		}
	}

	templateName, err := template.New("channel_name").Parse(c.Template)
	if err != nil {
		return "", err
	}

	var tplOut bytes.Buffer
	if err := templateName.Execute(&tplOut, c.templateVars); err != nil {
		return "", err
	}
	return tplOut.String(), nil
}

// resolveCreatorName reads the creator's username from the state. A username
// missing there is requested and added to it, so that sweeps don't repeat the
// request for every channel.
func (c ChanneltoRename) resolveCreatorName() (string, error) {
	var guildID string
	switch {
	case c.SecondaryChannel != nil:
		guildID = c.SecondaryChannel.GuildID
	case c.PrimaryChannel != nil:
		guildID = c.PrimaryChannel.GuildID
	}
	if name := usernameFromState(c.Session, guildID, c.Creator); name != "" {
		return name, nil
	}

	if !creatorRetryDue(c.Creator) {
		return "", fmt.Errorf("%w: username request failed recently", errNameUnavailable)
	}

	log.Debugw("creator missing from state, requesting it", "guild_id", guildID, "user_id", c.Creator)
	user, err := c.Session.User(c.Creator)
	if err != nil {
		recordCreatorFailure(c.Creator)
		return "", err
	}
	clearCreatorFailure(c.Creator)
	if err := c.Session.State.MemberAdd(&discordgo.Member{GuildID: guildID, User: user}); err != nil {
		log.Debugw("cache creator in state", "guild_id", guildID, "user_id", c.Creator, "error", err)
	}
	return user.Username, nil
}

// resolveGameName returns the game name to use for the current channel,
// falling back to the primary channel's default-name when no game can be
// detected. Returns "Game Unknown" only when neither is available.
func (c ChanneltoRename) resolveGameName() (string, error) {
	var game string

	switch {
	case c.PrimaryChannel != nil:
		user, err := c.Session.User(c.Creator)
		if err != nil {
			return "", fmt.Errorf("fetch creator: %w", err)
		}
		g, err := getMainActivityUser(c.Session, c.PrimaryChannel, user)
		if err != nil {
			return "", err
		}
		game = g
	case c.SecondaryChannel != nil:
		g, err := getMainActivity(c.Session, c.SecondaryChannel)
		if err != nil {
			return "", err
		}
		game = g
	default:
		return "Game Unknown", nil
	}

	if game != "" {
		return game, nil
	}

	parentID, err := c.parentChannelID()
	if err != nil {
		return "", err
	}
	if parentID == "" {
		return "", nil
	}

	fallback, err := getPrimaryChannelDefaultName(c.Session, parentID)
	if err != nil {
		return "", err
	}
	if fallback == "" {
		return "Game Unknown", nil
	}
	return fallback, nil
}

func (c ChanneltoRename) parentChannelID() (string, error) {
	if c.PrimaryChannel != nil {
		return c.PrimaryChannel.ID, nil
	}
	if c.SecondaryChannel == nil {
		return "", nil
	}
	var parent models.SecondaryChannel
	q := database.DB.Select("parent_channel_id").Where("channel_id = ?", c.SecondaryChannel.ID).First(&parent)
	if q.Error != nil {
		if errors.Is(q.Error, gorm.ErrRecordNotFound) {
			return "", nil
		}
		return "", fmt.Errorf("lookup parent of %s: %w", c.SecondaryChannel.ID, q.Error)
	}
	return parent.ParentChannelID, nil
}

// resolvePartySize counts users currently in the channel. For a brand-new
// secondary (PrimaryChannel set, SecondaryChannel nil) the size is 1: the
// user about to be moved into it.
func (c ChanneltoRename) resolvePartySize() string {
	if c.SecondaryChannel == nil {
		if c.PrimaryChannel != nil {
			return "1"
		}
		return "0"
	}
	users, err := getUsersInChannel(c.Session, c.SecondaryChannel)
	if err != nil {
		log.Errorw("count users in channel", "channel_id", c.SecondaryChannel.ID, "error", err)
		return "0"
	}
	return fmt.Sprintf("%d", len(users))
}

func neededVariables(template string) []string {
	toReturn := []string{}
	template_without_spaces := regexp.MustCompile(`\s+`).ReplaceAllString(template, "")
	r := regexp.MustCompile(`{{\.([^{}]*)}}`)
	matches := r.FindAllStringSubmatch(template_without_spaces, -1)
	for _, v := range matches {
		toReturn = append(toReturn, v[1])
	}
	return toReturn
}

// Test a template with fake data
func TestTemplate(s *discordgo.Session, tpl string) error {
	vars := &templateVars{
		Icao:        "Alfa",
		Number:      "1",
		GameName:    "Game Unknown",
		PartySize:   "14",
		CreatorName: "User",
	}

	templateName, err := template.New("test_template").Parse(tpl)
	if err != nil {
		return err
	}

	var tpl_out bytes.Buffer
	err = templateName.Execute(&tpl_out, vars)
	if err != nil {
		return err
	}

	return nil
}

func getICAO(position int) string {
	return icao[position%len(icao)]
}

func renameAllSecondaryChannels(s *discordgo.Session) {
	var channels []models.SecondaryChannel
	if err := database.DB.Find(&channels).Error; err != nil {
		log.Errorw("rename loop: list secondary channels", "error", err)
		return
	}
	for _, c := range channels {
		renameSecondaryIfDue(s, c.ChannelID)
	}
}

// nextSecondaryName renders the name a secondary channel should have, and
// reports whether it differs from the current one.
func nextSecondaryName(s *discordgo.Session, channelID string) (name string, changed bool, err error) {
	var record models.SecondaryChannel
	if err := database.DB.Where("channel_id = ?", channelID).First(&record).Error; err != nil {
		return "", false, fmt.Errorf("lookup secondary channel %s: %w", channelID, err)
	}

	secondaryChannel, err := channelFromState(s, channelID)
	if err != nil {
		return "", false, fmt.Errorf("fetch secondary channel: %w", err)
	}

	users, err := getUsersInChannel(s, secondaryChannel)
	if err != nil {
		// An outage or a new session empties the guild but leaves its channels in the state.
		return "", false, fmt.Errorf("%w: guild %s: %w", errNameUnavailable, secondaryChannel.GuildID, err)
	}
	if len(users) == 0 {
		return "", false, fmt.Errorf("%w: channel is empty", errNameUnavailable)
	}

	// The primary itself may be gone from Discord: its template is in the database.
	name, err = getChannelName(s, &discordgo.Channel{ID: record.ParentChannelID}, secondaryChannel, record.CreatorID)
	if err != nil {
		return "", false, err
	}
	return name, name != secondaryChannel.Name, nil
}

func getUsersInChannel(s *discordgo.Session, channel *discordgo.Channel) ([]string, error) {
	var users []string
	err := readGuild(s, channel.GuildID, func(g *discordgo.Guild) {
		for _, vs := range g.VoiceStates {
			if vs.ChannelID == channel.ID {
				users = append(users, vs.UserID)
			}
		}
	})
	return users, err
}

// getUserGames returns the names of the games a member is playing, none when
// their presence is unknown.
func getUserGames(s *discordgo.Session, guildID string, userID string) ([]string, error) {
	var games []string
	err := readGuild(s, guildID, func(g *discordgo.Guild) {
		for _, p := range g.Presences {
			if p.User.ID != userID {
				continue
			}
			for _, a := range p.Activities {
				if a.Type == discordgo.ActivityTypeGame || a.Type == discordgo.ActivityTypeCompeting {
					games = append(games, a.Name)
				}
			}
			return
		}
	})
	return games, err
}

func getMainActivity(s *discordgo.Session, channel *discordgo.Channel) (string, error) {
	users, err := getUsersInChannel(s, channel)
	if err != nil {
		return "", err
	}

	var activity []string
	for _, user := range users {
		games, err := getUserGames(s, channel.GuildID, user)
		if err != nil {
			return "", err
		}
		activity = append(activity, games...)
	}

	return mostCommon(activity), nil
}

func getMainActivityUser(s *discordgo.Session, channel *discordgo.Channel, User *discordgo.User) (string, error) {
	games, err := getUserGames(s, channel.GuildID, User.ID)
	if err != nil || len(games) == 0 {
		return "", err
	}
	return games[0], nil
}

// mostCommon returns the most frequent string in items. Ties are broken
// by lexicographic order so the result is deterministic regardless of map
// iteration order.
func mostCommon(items []string) string {
	if len(items) == 0 {
		return ""
	}
	counts := make(map[string]int)
	for _, v := range items {
		counts[v]++
	}
	keys := make([]string, 0, len(counts))
	for k := range counts {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool {
		if counts[keys[i]] != counts[keys[j]] {
			return counts[keys[i]] > counts[keys[j]]
		}
		return keys[i] < keys[j]
	})
	return keys[0]
}
