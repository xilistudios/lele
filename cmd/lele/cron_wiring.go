package main

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/xilistudios/lele/pkg/agent"
	"github.com/xilistudios/lele/pkg/config"
	"github.com/xilistudios/lele/pkg/cron"
	"github.com/xilistudios/lele/pkg/logger"
	"github.com/xilistudios/lele/pkg/tools"
)

func registerCronTool(al *agent.AgentLoop, cfg *config.Config) (*cron.CronService, *tools.CronTool) {
	cronStorePath := filepath.Join(cfg.WorkspacePath(), "cron", "jobs.json")

	cronService := cron.NewCronService(cronStorePath, nil)
	if s := al.Store(); s != nil {
		if err := cronService.SetStore(s.Cron()); err != nil {
			logger.WarnCF("cron", "Cron store unavailable; keeping the in-memory jobs", map[string]interface{}{"error": err.Error()})
		}
	}

	execTimeout := time.Duration(cfg.Tools.Cron.ExecTimeoutMinutes) * time.Minute
	cronTool := tools.NewCronTool(cronService, al.GetProvidable(), al.MessageBus(), cfg.WorkspacePath(), cfg.Agents.Defaults.RestrictToWorkspace, execTimeout, cfg)
	cronTool.SetSessionExistsCallback(func(sessionKey string) bool {
		sm := al.SessionManager()
		if sm == nil {
			return false
		}
		return sm.SessionExists(sessionKey)
	})
	al.RegisterTool(cronTool)

	cronService.SetOnJob(func(job *cron.CronJob) (string, error) {
		result := cronTool.ExecuteJob(context.Background(), job)
		if strings.HasPrefix(result, "Error:") {
			return result, fmt.Errorf("%s", result)
		}
		return result, nil
	})

	return cronService, cronTool
}
