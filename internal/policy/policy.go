// Package policy решает, можно ли агенту выполнять действие на экране.
package policy

import (
	"errors"
	"fmt"
	"os"
	"strings"
)

// Mode — режим доступа к экрану.
type Mode string

const (
	// Read — только чтение, ввод запрещён.
	Read Mode = "read"
	// Confirm — ввод разрешён только с явным confirm=true в аргументах.
	Confirm Mode = "confirm"
	// Full — ввод без ограничений.
	Full Mode = "full"
)

var (
	// ErrDenied — действие запрещено режимом.
	ErrDenied = errors.New("POLICY_DENIED")
	// ErrConfirm — нужно явное подтверждение.
	ErrConfirm = errors.New("CONFIRM_REQUIRED")
)

// Policy — режимы для реального экрана пользователя и для экрана агента.
type Policy struct {
	User  Mode
	Agent Mode
}

// FromEnv читает режимы из CU_USER_MODE и CU_AGENT_MODE.
// По умолчанию: :0 — confirm, :99 — full.
func FromEnv() Policy {
	p := Policy{User: Confirm, Agent: Full}
	if m := Mode(strings.TrimSpace(os.Getenv("CU_USER_MODE"))); m != "" {
		p.User = m
	}
	if m := Mode(strings.TrimSpace(os.Getenv("CU_AGENT_MODE"))); m != "" {
		p.Agent = m
	}
	return p
}

func (p Policy) modeFor(screen string) Mode {
	if screen == "user" {
		return p.User
	}
	return p.Agent
}

// Check проверяет действие. write=true для любого ввода (клик, ввод текста, фокус).
func (p Policy) Check(screen string, write, confirm bool) error {
	if !write {
		return nil
	}
	mode := p.modeFor(screen)
	switch mode {
	case Full:
		return nil
	case Confirm:
		if confirm {
			return nil
		}
		return fmt.Errorf("%w: экран %q в режиме confirm — передай confirm=true, если действие согласовано с пользователем", ErrConfirm, screen)
	case Read:
		return fmt.Errorf("%w: экран %q только для чтения (CU_USER_MODE=read)", ErrDenied, screen)
	default:
		return fmt.Errorf("%w: неизвестный режим %q", ErrDenied, mode)
	}
}

// Enabled — глобальный стоп-кран CU_DISABLE=1.
func Enabled() bool {
	v := strings.TrimSpace(os.Getenv("CU_DISABLE"))
	return v != "" && v != "0" && v != "false"
}
