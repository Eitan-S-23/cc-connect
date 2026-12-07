package projectcreate

import (
	"errors"
	"regexp"
	"strings"
	"unicode/utf8"
)

const MaxItems = 20

type Options struct {
	Templates       []string
	Providers       []string
	WorkRoot        string
	ServiceEndpoint bool
}

type Spec struct {
	Name, BotName, Agent, Template, Revision    string
	WorkDir, Provider, Model, Command, Endpoint string
}

var (
	ErrName        = errors.New("invalid or duplicate project name")
	ErrTemplate    = errors.New("template unavailable or changed")
	ErrDirectory   = errors.New("invalid project runtime directory")
	ErrAgent       = errors.New("agent executable unavailable")
	ErrEndpoint    = errors.New("a distinct service endpoint is required")
	ErrActiveBatch = errors.New("resume or cancel the current creation batch")
)

type Plan struct {
	Items []Spec
}

type Credentials struct {
	AppID, AppSecret, Owner, Platform string
}

var namePattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,63}$`)

func ValidName(name string) bool { return namePattern.MatchString(name) }

func Validate(plan Plan) error {
	if len(plan.Items) == 0 || len(plan.Items) > MaxItems {
		return errors.New("select between 1 and 20 projects")
	}
	names := map[string]bool{}
	for _, item := range plan.Items {
		if !ValidName(item.Name) || names[strings.ToLower(item.Name)] || strings.TrimSpace(item.BotName) == "" || utf8.RuneCountInString(item.BotName) > 60 || strings.ContainsAny(item.BotName, "\r\n\x00<>") || item.Agent == "" {
			return ErrName
		}
		names[strings.ToLower(item.Name)] = true
	}
	return nil
}
