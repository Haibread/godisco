package channels

import (
	"sync"
	"time"
)

// arrivalGrace is how long a moved member may take to show up in the state
// after Discord accepted the move: the voice-state update comes separately.
const arrivalGrace = 10 * time.Second

// arrivals holds the new secondary channels whose creator is on the way, so
// that reconciliation doesn't take them for abandoned ones. The value is when to
// stop waiting, zero while the move is still in progress.
var (
	arrivals   = make(map[string]time.Time)
	arrivalsMu sync.Mutex
)

func expectArrival(channelID string) {
	arrivalsMu.Lock()
	defer arrivalsMu.Unlock()
	arrivals[channelID] = time.Time{}
}

func arrivalMoved(channelID string) {
	arrivalsMu.Lock()
	defer arrivalsMu.Unlock()
	arrivals[channelID] = time.Now().Add(arrivalGrace)
}

func clearArrival(channelID string) {
	arrivalsMu.Lock()
	defer arrivalsMu.Unlock()
	delete(arrivals, channelID)
}

func isArriving(channelID string) bool {
	arrivalsMu.Lock()
	defer arrivalsMu.Unlock()
	until, ok := arrivals[channelID]
	return ok && (until.IsZero() || time.Now().Before(until))
}
