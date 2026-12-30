package channels

import (
	"time"

	"github.com/bwmarrin/discordgo"
)

func VCUpdate(s *discordgo.Session, i *discordgo.VoiceStateUpdate) {
	if i.BeforeUpdate == nil {
		userJoined(s, i)

	} else if i.BeforeUpdate.ChannelID != "" && i.ChannelID != i.BeforeUpdate.ChannelID && i.ChannelID != "" {
		userMoved(s, i)

	} else if i.ChannelID == i.BeforeUpdate.ChannelID {
		return

	} else if i.ChannelID == "" {
		userMoved(s, i)
	}

}

// GuildCreate catches up on what happened while the bot was disconnected,
// since voice and channel events are not replayed on a new gateway session.
func GuildCreate(s *discordgo.Session, e *discordgo.GuildCreate) {
	// An outage GUILD_CREATE lists no channels: trusting it would forget every secondary.
	if e.Unavailable {
		log.Debugw("reconcile: guild unavailable, skipping", "guild_id", e.ID)
		return
	}

	before := time.Now()
	s.State.RLock()
	existing := channelIDs(e.Guild)
	s.State.RUnlock()

	reconcileSecondaries(e.ID, existing, func(channelID string) bool {
		return isChannelEmpty(s, e.ID, channelID)
	}, before, channelDeleter(s))
}

// ChannelDelete forgets a secondary channel removed from Discord, by the bot
// itself or by hand.
func ChannelDelete(s *discordgo.Session, e *discordgo.ChannelDelete) {
	if err := deleteSecondaryRecord(e.ID); err != nil {
		log.Errorw("channel delete: delete secondary record", "channel_id", e.ID, "error", err)
	}
}

// PresenceUpdate triggers an immediate rename of the user's secondary
// channel when their game activity changes, so name updates feel live
// instead of waiting up to sweepInterval for the next sweep. The actual
// rename is rate-limited per channel by renameSecondaryIfDue.
func PresenceUpdate(s *discordgo.Session, p *discordgo.PresenceUpdate) {
	if p == nil || p.User == nil || p.GuildID == "" {
		return
	}
	var channelID string
	err := readGuild(s, p.GuildID, func(g *discordgo.Guild) {
		for _, vs := range g.VoiceStates {
			if vs.UserID == p.User.ID {
				channelID = vs.ChannelID
				break
			}
		}
	})
	if err != nil || channelID == "" {
		return
	}
	if !isChannelSecondary(s, channelID) {
		return
	}
	go renameSecondaryIfDue(s, channelID)
}
