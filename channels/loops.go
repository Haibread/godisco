package channels

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/bwmarrin/discordgo"
)

const (
	// sweepInterval is the period between full secondary-channel rename sweeps.
	// A sweep that changes no name costs no Discord call.
	sweepInterval = time.Minute
	// renameInterval is the minimum time between two rename attempts on the same
	// channel. Discord rate-limits channel renames to 2 per 10 minutes, so 5
	// minutes is the safe lower bound.
	renameInterval = 5 * time.Minute
)

var (
	lastRenameTimes = make(map[string]time.Time)
	lastRenameMu    sync.Mutex
)

// StartChannelLoops launches background loops that maintain managed channels.
// The returned WaitGroup is signalled when all loops have exited; cancelling
// ctx triggers shutdown.
func StartChannelLoops(ctx context.Context, s *discordgo.Session) *sync.WaitGroup {
	log.Info("Starting channel loops")
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		secondaryChannelRenameLoop(ctx, s)
	}()
	return &wg
}

func secondaryChannelRenameLoop(ctx context.Context, s *discordgo.Session) {
	ticker := time.NewTicker(sweepInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			log.Info("Stopping secondary channel rename loop")
			return
		case <-ticker.C:
			log.Debug("Checking for secondary channel rename")
			renameAllSecondaryChannels(s)
		}
	}
}

// renameSecondaryIfDue renames a single secondary channel if its name changed
// and no rename was attempted in the last renameInterval. Both the periodic
// sweep and the presence-change handler funnel through here so they share one
// rate budget.
func renameSecondaryIfDue(s *discordgo.Session, channelID string) {
	if renameThrottled(channelID) {
		return
	}
	name, changed, err := nextSecondaryName(s, channelID)
	if errors.Is(err, errNameUnavailable) {
		log.Debugw("leaving secondary channel name alone", "channel_id", channelID, "reason", err)
		return
	}
	if err != nil {
		log.Errorw("compute secondary channel name", "channel_id", channelID, "error", err)
		return
	}
	if !changed || !reserveRename(channelID) {
		return
	}

	log.Debugw("renaming secondary channel", "channel_id", channelID, "name", name)
	// Waiting out a rate limit would stall the sweep for minutes, then apply a
	// stale name: fail instead, and let a later sweep retry.
	if _, err := s.ChannelEdit(channelID, &discordgo.ChannelEdit{Name: name}, discordgo.WithRetryOnRatelimit(false)); err != nil {
		log.Errorw("rename secondary channel", "channel_id", channelID, "name", name, "error", err)
	}
}

func renameThrottled(channelID string) bool {
	lastRenameMu.Lock()
	defer lastRenameMu.Unlock()
	return renameThrottledLocked(channelID)
}

func renameThrottledLocked(channelID string) bool {
	last, ok := lastRenameTimes[channelID]
	return ok && time.Since(last) < renameInterval
}

// reserveRename starts the channel's throttle and reports whether the caller
// may rename it. A failed rename keeps its reservation, which is what stops
// every sweep from retrying it.
func reserveRename(channelID string) bool {
	lastRenameMu.Lock()
	defer lastRenameMu.Unlock()
	if renameThrottledLocked(channelID) {
		return false
	}
	lastRenameTimes[channelID] = time.Now()
	return true
}

// clearRenameThrottle drops the throttle entry for a deleted secondary
// channel so the map doesn't accumulate dead IDs.
func clearRenameThrottle(channelID string) {
	lastRenameMu.Lock()
	delete(lastRenameTimes, channelID)
	lastRenameMu.Unlock()
}
