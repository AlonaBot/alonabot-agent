package lifecycle

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/AlonaBot/AlonaBot/sdk"
	"github.com/AlonaBot/AlonaBot/sdk/component"
	"github.com/AlonaBot/alonabot-agent/internal/config"
	"github.com/AlonaBot/alonabot-agent/internal/mcp"
)

// Services 只持有启动、激活与停止时需要的操作。
type Services struct {
	SweepWorkspace func(context.Context, string)
	Configuration  *config.Configuration
	ResetEstimates func()
	Models         interface {
		Reload(context.Context, config.Configuration) error
		Activate(context.Context)
		Stop()
	}
	Personas interface {
		SetBasePersona(string)
		GetBasePersona() string
		PersonaPrompt(context.Context, string) (string, error)
	}
	Skills interface {
		Start(map[string]json.RawMessage)
	}
	Connections interface {
		Reset([]mcp.Server)
		CloseMCP(context.Context) error
	}
	Operations interface {
		Reset()
		PublishOperations(context.Context)
	}
	Turns interface {
		Recover(context.Context)
		Stop(context.Context) error
	}
}

// Register 启动时装载配置，Core 激活后才恢复中断和发布目录。
func (s Services) Register(p *sdk.Plugin) {
	p.OnStart(func(ctx context.Context) error {
		parsed, err := config.ReadConfiguration(p.Config())
		if err != nil {
			return err
		}
		if err := s.Models.Reload(ctx, parsed); err != nil {
			return err
		}
		*s.Configuration = parsed
		s.ResetEstimates()
		s.Personas.SetBasePersona(p.Config().String(config.DefaultPersonaKey))
		if name := s.Personas.GetBasePersona(); name != "" {
			if _, err := s.Personas.PersonaPrompt(ctx, name); err != nil {
				return fmt.Errorf("%s: %w", config.DefaultPersonaKey, err)
			}
		}
		s.Skills.Start(p.Config().Dict(config.SkillsEnabledKey))
		s.Connections.Reset(parsed.MCPServers)
		s.Operations.Reset()
		return nil
	})
	stopSweep := func() {}
	p.OnActivated(func(ctx context.Context) {
		var sweep context.Context
		sweep, stopSweep = context.WithCancel(context.Background())
		go s.SweepWorkspace(sweep, component.DataDir(ctx))
		s.Models.Activate(ctx)
		s.Turns.Recover(ctx)
		s.Operations.PublishOperations(ctx)
	})
	p.OnStop(func(ctx context.Context) error {
		stopSweep()
		s.Models.Stop()
		return errors.Join(s.Turns.Stop(ctx), s.Connections.CloseMCP(ctx))
	})
}
