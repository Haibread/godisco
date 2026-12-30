# Architecture

## Overview

godisco is a single process holding one Discord gateway session. It reacts to
gateway events, calls the Discord REST API to create, move, rename and delete
voice channels, and records the channels it manages in a local SQLite database.
Commands to run it are in the [README](README.md#getting-started).

```mermaid
flowchart LR
    discord["Discord"]
    main["app/godisco"]
    channels["channels"]
    commands["commands"]
    database["database"]
    sqlite[("config/channels.db")]

    discord -->|"gateway events, websocket"| channels
    discord -->|"slash commands, websocket"| commands
    channels -->|"create, move, rename, delete, REST"| discord
    commands -->|"registers commands, REST"| discord
    main -->|"registers handlers, starts loops"| channels
    main -->|"registers commands"| commands
    channels -->|"reads and writes records"| database
    commands -->|"creates primaries via channels"| channels
    database -->|"GORM, pure-Go SQLite"| sqlite
```

## Components

- **`app/godisco`** — entrypoint. Loads the configuration, opens the database,
  registers the handlers, opens the session and owns shutdown.
- **`channels`** — the core of the bot: voice-state handling, reconciliation,
  name templates and the rename loop.
- **`commands`** — registers the slash commands and handles them. Primary
  channels are created through `channels`.
- **`database`** — opens the SQLite database and runs the migrations.
- **`models`** — the `PrimaryChannel` and `SecondaryChannel` GORM models.
- **`logging`** — builds the zap logger injected into the other packages.
- **`health`** — the running bot touches a heartbeat file while the gateway
  acknowledges its heartbeats; `godisco healthcheck`, the image's
  `HEALTHCHECK`, fails when that file is older than a minute.

## Data flow

**Voice-state updates.** `channels.VCUpdate` receives every voice-state change.
Joining a primary channel creates a secondary channel, records it and moves the
user into it. Leaving a secondary channel that ends up empty deletes the channel
and its record. So does a failed move, since nobody would ever leave the new
channel. A channel whose record cannot be written is deleted from Discord right
away: without a record, nothing would clean it up.

**Reconciliation.** `channels.GuildCreate` runs on every `GUILD_CREATE`, so at
startup and after each new gateway session. It compares the guild's records
with the channels and voice states Discord reports:

| Channel on Discord | Action |
| --- | --- |
| missing | drop the record |
| present and empty | delete the channel, then drop the record |
| present and occupied | keep both |

Occupancy is read again right before each deletion, since members keep joining
meanwhile. A failed channel deletion, here or on a voice-state update, keeps the record,
and the next `GUILD_CREATE` retries it. Discord answering "unknown channel"
counts as already deleted.

**Manual deletions.** `channels.ChannelDelete` drops the record of a secondary
channel as soon as it disappears from Discord, whoever removed it.

**Renames.** `channels/loops.go` walks every record every minute, renders its
template and renames the channel when the name changed. A channel missing from
the state is logged and skipped, so one bad record cannot stop the sweep. A
channel keeps its name while it is empty, while its guild is missing from the
state or unavailable, as during a Discord outage, or while a template value
cannot be resolved.
`channels.PresenceUpdate` renames a member's secondary channel as soon as their
activity changes. Both paths share one per-channel throttle, dropped with the
channel's record. It starts at a rename attempt, not at a check that leaves the
name alone.

## State and persistence

The SQLite database, `config/channels.db` unless `db_path` moves it, holds two
tables: `primary_channels` (template and default name of each primary) and
`secondary_channels` (one row per live secondary, with its parent and creator).
The Discord session state, kept in memory by discordgo, is the source of truth
for what exists and who is connected. The database only says which channels the
bot manages.

## Design decisions

**Reconciling on `GUILD_CREATE`, not on a timer.** The gateway replays nothing
across a new session, so events are only lost around one, and `GUILD_CREATE` is
what delivers the snapshot needed to compare against. A timer would add Discord
calls while the handlers already keep the records right in a running session.

**SQLite through a pure-Go driver.** `ncruces/go-sqlite3` builds without cgo,
so the binary is static, cross-compiles without a C toolchain and runs on an
image with no libc. It reads and writes the same database file as the cgo
drivers.

**Configuration paths default to `config/`.** The config file and the
database are found under the relative `config/` directory unless a flag, an
environment variable or the config file names another path, so a checkout and
the image's `/app/config` volume work with no setting at all. The database path
does not follow the config file: a config file mounted read-only, such as a
secret, leaves the database in its writable volume. The token has no flag,
which would show it in the process list.

**Ranks are derived from the records.** A channel's number is its position among
the sorted IDs of its siblings, and a new channel ranks after all of them. No
counter can drift, but a stale record shifts every number, which is what
reconciliation protects against.

**A channel is renamed at most once every 5 minutes.** Discord rate-limits
channel renames to 2 per 10 minutes per channel, so the presence-triggered
renames go through the same throttle as the sweep instead of their own. A failed
or rate-limited rename counts as an attempt: it is retried once the throttle
expires, neither on every sweep nor by waiting inside one, which would hold up
the other channels.

**The sweep runs more often than the throttle allows renames.** It applies the
renames the throttle turned down, and the changes no presence event announces,
such as `{{.Number}}` and `{{.PartySize}}`. It reads everything from memory and
SQLite, so a sweep that changes no name costs no Discord call. The one exception
is a creator whose username is missing from the session state: it is requested,
then kept there. A failed request is repeated at most every 5 minutes per
creator.

## Invariants and constraints

- Ranks are 1-based everywhere: `{{.Number}}`, the `#<rank> <default-name>`
  fallback, and `{{.Icao}}`, where rank 1 is Alfa.
- `{{.Icao}}` wraps back to Alfa after Zulu.
- An unavailable guild's `GUILD_CREATE` lists no channels and never reaches
  reconciliation, otherwise it would drop every record.
- A new gateway session empties each guild in the state until its
  `GUILD_CREATE`. No channel of such a guild counts as empty, so none is
  deleted; the reconciliation that follows cleans up.
- Reconciliation ignores records created after it started, and those whose
  creator is still being moved in: their channel can be empty, or absent from
  the snapshot.
- discordgo's state getters return pointers the gateway goroutine keeps writing
  to. `channels` reads what they point at under the state lock, through
  [`channels/state.go`](channels/state.go), and never calls a getter while
  holding it: they take the same lock. discordgo itself updates a member's
  username without that lock, so that one read can still race.
- A member can have no cached presence. The name template treats it as having
  no activity.

## Limitations

- One process per database: SQLite and the in-memory session state assume a
  single writer.
- A primary channel deleted by hand keeps its record.
