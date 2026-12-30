package main

import (
	"context"
	"fmt"
	"log"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/Haibread/godisco/channels"
	"github.com/Haibread/godisco/commands"
	"github.com/Haibread/godisco/database"
	"github.com/Haibread/godisco/health"
	"github.com/Haibread/godisco/logging"
	"github.com/bwmarrin/discordgo"
	"github.com/fsnotify/fsnotify"
	"github.com/spf13/viper"
	"go.uber.org/zap"
)

func main() {
	if len(os.Args) > 1 && os.Args[1] == "healthcheck" {
		if err := health.Check(health.Path(), time.Now(), health.MaxAge); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}

	logger, syncLogger := logging.InitLogger()
	defer func() {
		// zap's Sync can return ENOTTY/EBADF on stderr in some environments;
		// nothing actionable beyond logging it.
		if err := syncLogger(); err != nil {
			logger.Debugw("logger sync", "error", err)
		}
	}()

	logger.Infow("starting godisco", "version", version)

	channels.SetLogger(logger)
	database.SetLogger(logger)

	initconfig()
	logger.Infow("configuration loaded", "config_file", viper.ConfigFileUsed(), "db_path", viper.GetString(keyDBPath))
	database.InitDB(viper.GetString(keyDBPath))

	dg, err := discordgo.New("Bot " + viper.GetString("token"))
	if err != nil {
		logger.Fatal("error creating discord session, ", err)
	}

	dg.Identify.Intents = discordgo.IntentsGuilds | discordgo.IntentsGuildMessages | discordgo.IntentsGuildVoiceStates | discordgo.IntentsGuildPresences

	logger.Info("Adding handlers")
	if err := commands.RegisterCommands(dg, logger); err != nil {
		logger.Fatalf("Failed to register commands: %v", err)
	}
	dg.AddHandler(channels.VCUpdate)
	dg.AddHandler(channels.GuildCreate)
	dg.AddHandler(channels.ChannelDelete)
	dg.AddHandler(channels.PresenceUpdate)
	if status := viper.GetString("bot_status"); status != "" {
		addStatusHandler(dg, logger, status, viper.GetString("bot_activity_type"))
	}

	logger.Info("Opening Websocket connection")
	err = dg.Open()
	if err != nil {
		logger.Fatalf("Could not open Websocket connection %s", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	loopsDone := channels.StartChannelLoops(ctx, dg)
	go health.Run(ctx, health.Path(), func() time.Time {
		dg.RLock()
		defer dg.RUnlock()
		return dg.LastHeartbeatAck
	}, func(err error) {
		logger.Warnw("health beat", "error", err)
	})

	logger.Info("Bot is now running.  Press CTRL-C to exit.")
	sc := make(chan os.Signal, 1)
	signal.Notify(sc, syscall.SIGINT, syscall.SIGTERM, os.Interrupt)
	<-sc

	logger.Info("Shutting down")
	cancel()
	loopsDone.Wait()
	commands.RemoveCommands(dg, logger)
	if err := dg.Close(); err != nil {
		logger.Warnw("close discord session", "error", err)
	}
}

func initconfig() {
	viper.SetDefault("token", "")
	viper.SetDefault("bot_status", "")
	viper.SetDefault("bot_activity_type", "Listening")
	viper.SetConfigName("config")
	viper.AddConfigPath("config")
	viper.SetConfigType("yaml")
	err := loadConfig(viper.GetViper(), os.Args[1:])
	if err != nil {
		log.Fatal(err)
	}
	viper.OnConfigChange(func(e fsnotify.Event) {
		fmt.Println("Config file changed:", e.Name)
	})
	viper.WatchConfig()
}

// addStatusHandler sets the status on READY, which each new gateway session
// sends and starts without one. Identify.Presence cannot carry it: discordgo
// encodes the activity as "game", a field removed in gateway v8.
func addStatusHandler(dg *discordgo.Session, logger *zap.SugaredLogger, status, activityType string) {
	dg.AddHandler(func(s *discordgo.Session, _ *discordgo.Ready) {
		if err := s.UpdateStatusComplex(discordgo.UpdateStatusData{
			Activities: []*discordgo.Activity{{
				Name: status,
				Type: parseActivityType(activityType),
			}},
		}); err != nil {
			logger.Warnw("update bot status", "error", err)
		}
	})
}

// parseActivityType maps the bot_activity_type config string to a discordgo
// ActivityType. Unknown values fall back to Listening to preserve the
// previous default.
func parseActivityType(s string) discordgo.ActivityType {
	switch strings.ToLower(s) {
	case "playing":
		return discordgo.ActivityTypeGame
	case "watching":
		return discordgo.ActivityTypeWatching
	case "competing":
		return discordgo.ActivityTypeCompeting
	case "streaming":
		return discordgo.ActivityTypeStreaming
	default:
		return discordgo.ActivityTypeListening
	}
}
