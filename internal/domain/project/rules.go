package project

import (
	"context"
	"encoding/json/v2"
	"slices"

	"github.com/yousysadmin/ihttp/internal/core/ids"
	"github.com/yousysadmin/ihttp/internal/domain/rules"
	"github.com/yousysadmin/ihttp/internal/models/project"
)

// AttachRules keeps what the rules hook remembers in step with the open
// project. Another project starts from nothing. In the same one the
// captured values stay, and a rule that was edited or switched on starts
// its count over.
func (s *Service) AttachRules(hook *rules.Service) {
	s.Watch(func(prev, next *Active) {
		if prev == nil || next == nil || prev.Project.ID != next.Project.ID {
			hook.Reset()

			return
		}

		for _, r := range next.Project.Settings.Rules {
			now := ruleText(r)
			same := func(old project.Rule) bool { return old.ID == r.ID && ruleText(old) == now }

			if !slices.ContainsFunc(prev.Project.Settings.Rules, same) {
				hook.Rearm(r.ID)
			}
		}
	})
}

// ruleText is a rule as it is stored, which is how two are compared: the
// console sends the whole list back, and a list that was empty comes back
// missing.
func ruleText(r project.Rule) string {
	data, err := json.Marshal(r)
	if err != nil {
		return ""
	}

	return string(data)
}

// AddRule appends a rule to the open project and answers with it as it
// was stored. Unlike writing the whole list back, it cannot undo an edit
// made meanwhile.
func (s *Service) AddRule(ctx context.Context, r project.Rule) (project.Rule, error) {
	r.ID = ids.New()

	p, err := s.UpdateSettings(ctx, func(set *project.Settings) error {
		set.Rules = append(slices.Clone(set.Rules), r)

		return nil
	})
	if err != nil {
		return project.Rule{}, err
	}

	return p.Settings.Rules[len(p.Settings.Rules)-1], nil
}

// SwitchRule turns one rule of the open project on or off.
func (s *Service) SwitchRule(ctx context.Context, id string, enabled bool) (project.Rule, error) {
	var at int

	p, err := s.UpdateSettings(ctx, func(set *project.Settings) error {
		at = slices.IndexFunc(set.Rules, func(r project.Rule) bool { return r.ID == id })
		if at < 0 {
			return ErrRuleNotFound
		}

		set.Rules = slices.Clone(set.Rules)
		set.Rules[at].Enabled = enabled

		return nil
	})
	if err != nil {
		return project.Rule{}, err
	}

	return p.Settings.Rules[at], nil
}
