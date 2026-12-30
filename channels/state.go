package channels

import "github.com/bwmarrin/discordgo"

// The State getters return pointers the gateway goroutine keeps writing to, so
// what they point at is only read under the state lock.

// readGuild runs read on a guild with the state locked. read must not call a
// State method: they take the same lock, and nesting it can deadlock.
func readGuild(s *discordgo.Session, guildID string, read func(g *discordgo.Guild)) error {
	guild, err := s.State.Guild(guildID)
	if err != nil {
		return err
	}
	s.State.RLock()
	defer s.State.RUnlock()
	read(guild)
	return nil
}

// channelFromState returns a copy of a channel.
func channelFromState(s *discordgo.Session, channelID string) (*discordgo.Channel, error) {
	channel, err := s.State.Channel(channelID)
	if err != nil {
		return nil, err
	}
	s.State.RLock()
	defer s.State.RUnlock()
	snapshot := *channel
	return &snapshot, nil
}

// usernameFromState returns "" when the state doesn't know the member's name.
func usernameFromState(s *discordgo.Session, guildID, userID string) string {
	member, err := s.State.Member(guildID, userID)
	if err != nil {
		return ""
	}
	s.State.RLock()
	defer s.State.RUnlock()
	return member.User.Username
}
