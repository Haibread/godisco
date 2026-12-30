package channels

import (
	"errors"
	"fmt"
	"time"

	"github.com/Haibread/godisco/database"
	"github.com/Haibread/godisco/models"
	"github.com/bwmarrin/discordgo"
)

func channelIDs(g *discordgo.Guild) map[string]bool {
	ids := make(map[string]bool, len(g.Channels))
	for _, c := range g.Channels {
		ids[c.ID] = true
	}
	return ids
}

// reconcileSecondaries repairs the records of a guild against what Discord
// reports. A record whose channel is gone is dropped, and an empty channel is
// deleted along with its record.
//
// isEmpty is asked right before each deletion rather than once for all: members
// keep joining while the previous channels are being deleted.
//
// Records created at or after before, and those still waiting for their creator
// to be moved in, are skipped: their channel may be empty, or missing from a
// snapshot taken before they existed.
func reconcileSecondaries(guildID string, existing map[string]bool, isEmpty func(channelID string) bool, before time.Time, deleteChannel func(channelID string) error) {
	var secondaries []models.SecondaryChannel
	if err := database.DB.Where("guild_id = ?", guildID).Find(&secondaries).Error; err != nil {
		log.Errorw("reconcile: list secondary channels", "guild_id", guildID, "error", err)
		return
	}
	log.Debugw("reconcile: start", "guild_id", guildID, "records", len(secondaries))

	for _, c := range secondaries {
		switch {
		case !c.CreatedAt.Before(before) || isArriving(c.ChannelID):
			log.Debugw("reconcile: skip recent record", "channel_id", c.ChannelID)
		case !isEmpty(c.ChannelID):
			log.Debugw("reconcile: channel in use", "channel_id", c.ChannelID)
		case existing[c.ChannelID]:
			log.Infow("reconcile: deleting empty secondary", "channel_id", c.ChannelID, "guild_id", guildID, "name", c.Name)
			if err := deleteSecondary(c.ChannelID, deleteChannel); err != nil {
				log.Errorw("reconcile: delete empty secondary",
					"channel_id", c.ChannelID, "guild_id", guildID, "error", err)
			}
		default:
			log.Infow("reconcile: dropping record of missing secondary", "channel_id", c.ChannelID, "guild_id", guildID, "name", c.Name)
			if err := deleteSecondaryRecord(c.ChannelID); err != nil {
				log.Errorw("reconcile: delete secondary record", "channel_id", c.ChannelID, "error", err)
			}
		}
	}
}

func channelDeleter(s *discordgo.Session) func(channelID string) error {
	return func(channelID string) error {
		_, err := s.ChannelDelete(channelID)
		return err
	}
}

// deleteSecondary deletes a secondary channel, then its record. The record
// outlives a refused deletion, so that the next reconciliation retries it.
func deleteSecondary(channelID string, deleteChannel func(channelID string) error) error {
	if err := deleteChannel(channelID); err != nil && !isUnknownChannel(err) {
		return fmt.Errorf("delete channel: %w", err)
	}
	if err := deleteSecondaryRecord(channelID); err != nil {
		return fmt.Errorf("delete record: %w", err)
	}
	return nil
}

func isUnknownChannel(err error) bool {
	var restErr *discordgo.RESTError
	return errors.As(err, &restErr) && restErr.Message != nil && restErr.Message.Code == discordgo.ErrCodeUnknownChannel
}

func deleteSecondaryRecord(channelID string) error {
	clearRenameThrottle(channelID)
	clearArrival(channelID)
	return database.DB.Unscoped().Where("channel_id = ?", channelID).Delete(&models.SecondaryChannel{}).Error
}
