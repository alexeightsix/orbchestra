package client

import (
	"context"
	"os/exec"
	"time"

	"github.com/alexeightsix/orbchestra/client/api"
)

// This file has a method for each call of the API, by its operationId in openapi.json.

// Create makes an orb and returns when it can be used. "eng-123" and "orb-eng-123" are the
// same name. With "" the orb gets a name of its own, such as orb-sunny-otter.
func (c *Client) Create(ctx context.Context, name string) (*Orb, error) {
	orb, err := c.StartCreating(ctx, name)
	if err != nil {
		return nil, err
	}
	return orb, orb.Wait(ctx)
}

// StartCreating is [Client.Create] without the waiting. [Orb.Wait] does that.
func (c *Client) StartCreating(ctx context.Context, name string) (*Orb, error) {
	answer, err := c.calls.CreateOrbWithResponse(ctx, api.CreateOrbJSONRequestBody{Name: name})
	if err != nil {
		return nil, err
	}
	return &Orb{*answer.JSON200, c}, nil
}

// NewOrb says how a new orb is made, as the options of the command create do. Left out is
// the default: a name from the setting names.pattern, and normal priority.
type NewOrb struct {
	Name, Pattern string
	Priority      string        // low, normal or high
	PriorityFor   time.Duration // how long a low or high priority lasts; 0 is for ever
	Host          string        // for a session: another host, a name for ssh, whose orbs makes it
}

// SessionSource says which coding session of Claude Code or Codex goes on in a new orb. Left
// out is the newest one.
type SessionSource struct {
	Orb    string // of this orb; "" is the computer that runs the daemon
	ID     string
	Folder string // its project folder: in an orb, below its home folder unless it starts with /
	Agent  string // claude or codex
}

// Sessions lists the sessions that can be moved or cloned, newest first for each agent.
func (c *Client) Sessions(ctx context.Context, from SessionSource) ([]api.Session, error) {
	answer, err := c.calls.ListSessionsWithResponse(ctx, &api.ListSessionsParams{Orb: from.Orb, Folder: from.Folder, Agent: from.Agent})
	if err != nil {
		return nil, err
	}
	return *answer.JSON200, nil
}

// CloneSession makes orbs in which a session goes on, with its conversation and its project
// folder as they are, on a git branch of their own. The original goes on. It returns when
// they can be used.
func (c *Client) CloneSession(ctx context.Context, from SessionSource, to NewOrb, count int) ([]*Orb, error) {
	answer, err := c.calls.CloneSessionWithResponse(ctx, api.CloneSessionJSONRequestBody{
		From: from.Orb, Session: from.ID, Folder: from.Folder, Agent: api.CloneSessionJSONBodyAgent(from.Agent),
		Name: to.Name, Pattern: to.Pattern, Priority: api.CloneSessionJSONBodyPriority(to.Priority), For: durationText(to.PriorityFor), Count: count, To: to.Host})
	if err != nil {
		return nil, err
	}
	return c.waitFor(ctx, *answer.JSON200)
}

// MoveSession is [Client.CloneSession] for one orb, and then the agent where it was ends, and
// its orb stops. If it fails, the original goes on as it was.
func (c *Client) MoveSession(ctx context.Context, from SessionSource, to NewOrb) (*Orb, error) {
	answer, err := c.calls.MoveSessionWithResponse(ctx, api.MoveSessionJSONRequestBody{
		From: from.Orb, Session: from.ID, Folder: from.Folder, Agent: api.MoveSessionJSONBodyAgent(from.Agent),
		Name: to.Name, Pattern: to.Pattern, Priority: api.MoveSessionJSONBodyPriority(to.Priority), For: durationText(to.PriorityFor), To: to.Host})
	if err != nil {
		return nil, err
	}
	orbs, err := c.waitFor(ctx, *answer.JSON200)
	if err != nil {
		return nil, err
	}
	return orbs[0], nil
}

func durationText(d time.Duration) string {
	if d == 0 {
		return ""
	}
	return d.String()
}

// waitFor returns when the orbs can be used.
func (c *Client) waitFor(ctx context.Context, made []api.Orb) ([]*Orb, error) {
	var orbs []*Orb
	for _, m := range made {
		orb := &Orb{m, c}
		if err := orb.Wait(ctx); err != nil {
			return nil, err
		}
		orbs = append(orbs, orb)
	}
	return orbs, nil
}

// List returns all orbs, sorted by name.
func (c *Client) List(ctx context.Context) ([]*Orb, error) {
	answer, err := c.calls.ListOrbsWithResponse(ctx)
	if err != nil {
		return nil, err
	}
	var orbs []*Orb
	for _, orb := range *answer.JSON200 {
		orbs = append(orbs, &Orb{orb, c})
	}
	return orbs, nil
}

// SuggestName returns a name that no orb has. The pattern can be "", for the one in the
// settings, or text with {adjective}, {noun}, {number} and {date}.
func (c *Client) SuggestName(ctx context.Context, pattern string) (string, error) {
	answer, err := c.calls.SuggestNameWithResponse(ctx, &api.SuggestNameParams{Pattern: pattern})
	if err != nil {
		return "", err
	}
	return answer.JSON200.Name, nil
}

// Get returns one orb. [IsNotFound] tells whether the error is that there is none.
func (c *Client) Get(ctx context.Context, name string) (*Orb, error) {
	answer, err := c.calls.GetOrbWithResponse(ctx, name, nil)
	if err != nil {
		return nil, err
	}
	return &Orb{*answer.JSON200, c}, nil
}

// Refresh asks for the orb's present state.
func (orb *Orb) Refresh(ctx context.Context) error {
	now, err := orb.client.Get(ctx, orb.Name)
	if err != nil {
		return err
	}
	orb.Orb = now.Orb
	return nil
}

// Start starts a stopped orb.
func (orb *Orb) Start(ctx context.Context) error {
	answer, err := orb.client.calls.StartOrbWithResponse(ctx, orb.Name)
	if err != nil {
		return err
	}
	orb.Orb = *answer.JSON200
	return nil
}

// Stop stops it. Its files stay.
func (orb *Orb) Stop(ctx context.Context) error {
	answer, err := orb.client.calls.StopOrbWithResponse(ctx, orb.Name)
	if err != nil {
		return err
	}
	orb.Orb = *answer.JSON200
	return nil
}

// Rename gives it another name.
func (orb *Orb) Rename(ctx context.Context, name string) error {
	answer, err := orb.client.calls.RenameOrbWithResponse(ctx, orb.Name, api.RenameOrbJSONRequestBody{Name: name})
	if err != nil {
		return err
	}
	orb.Orb = *answer.JSON200
	return nil
}

// Update applies the machine's configuration as it is now, and returns when that is done.
func (orb *Orb) Update(ctx context.Context) error {
	answer, err := orb.client.calls.UpdateOrbWithResponse(ctx, orb.Name)
	if err != nil {
		return err
	}
	orb.Orb = *answer.JSON200
	return orb.Wait(ctx)
}

// Delete deletes the orb and everything in it, at once.
func (orb *Orb) Delete(ctx context.Context) error {
	_, err := orb.client.calls.DeleteOrbWithResponse(ctx, orb.Name)
	return err
}

// DeleteIn deletes the orb after a while, unless [Orb.Keep] is called before that. It waits
// until nobody has used a terminal in the orb for 10 minutes. A second call replaces the time
// of the first.
func (orb *Orb) DeleteIn(ctx context.Context, wait time.Duration) error {
	answer, err := orb.client.calls.DeleteOrbLaterWithResponse(ctx, orb.Name, api.DeleteOrbLaterJSONRequestBody{In: wait.String()})
	if err != nil {
		return err
	}
	orb.Orb = *answer.JSON200
	return nil
}

// Keep takes back [Orb.DeleteIn].
func (orb *Orb) Keep(ctx context.Context) error {
	answer, err := orb.client.calls.KeepOrbWithResponse(ctx, orb.Name)
	if err != nil {
		return err
	}
	orb.Orb = *answer.JSON200
	return nil
}

// SetPriority says how much of the shared cores the orb gets beside others: "low", "normal"
// or "high". It is normal again after the duration, where 0 is no end.
func (orb *Orb) SetPriority(ctx context.Context, priority string, duration time.Duration) error {
	body := api.SetPriorityJSONRequestBody{Priority: api.SetPriorityJSONBodyPriority(priority)}
	if duration > 0 {
		body.For = duration.String()
	}
	answer, err := orb.client.calls.SetPriorityWithResponse(ctx, orb.Name, body)
	if err != nil {
		return err
	}
	orb.Orb = *answer.JSON200
	return nil
}

// ShellCommand opens the orb's shell. It needs a terminal: connect yours, then run it.
// The shell goes on when the terminal closes, and the next one finds it as it was.
func (orb *Orb) ShellCommand(ctx context.Context) (*exec.Cmd, error) {
	answer, err := orb.client.calls.AttachOrbWithResponse(ctx, orb.Name)
	if err != nil {
		return nil, err
	}
	return localCommand(ctx, answer.JSON200.Argv), nil
}

// Log is what was done to an orb. It is kept for 30 days, also when the orb is gone.
func (c *Client) Log(ctx context.Context, name string) (string, error) {
	answer, err := c.calls.OrbLogWithResponse(ctx, name)
	if err != nil {
		return "", err
	}
	return answer.JSON200.Log, nil
}

// APILog returns who did what with the API, and how it ended, the newest last. The zero value of
// which is the last 100 changes, and its fields choose others.
func (c *Client) APILog(ctx context.Context, which api.APILogParams) ([]api.LogLine, error) {
	answer, err := c.calls.APILogWithResponse(ctx, &which)
	if err != nil {
		return nil, err
	}
	return *answer.JSON200, nil
}

// SaveTailscaleKey keeps an auth key of Tailscale, with which new orbs join your tailnet.
func (c *Client) SaveTailscaleKey(ctx context.Context, key string) error {
	_, err := c.calls.SaveTailscaleKeyWithResponse(ctx, api.SaveTailscaleKeyJSONRequestBody{TailscaleKey: key})
	return err
}

// Pool returns the cores and memory that the orbs share, or nil while the driver, OrbStack or
// Incus, is off.
func (c *Client) Pool(ctx context.Context) (*api.Pool, error) {
	answer, err := c.calls.GetPoolWithResponse(ctx)
	if err != nil {
		return nil, err
	}
	if answer.JSON200.Cores == 0 { // the answer was null
		return nil, nil
	}
	return answer.JSON200, nil
}

// Settings returns all settings, with their values, defaults and ranges.
func (c *Client) Settings(ctx context.Context) ([]api.Setting, error) {
	answer, err := c.calls.ListSettingsWithResponse(ctx, nil)
	if err != nil {
		return nil, err
	}
	return *answer.JSON200, nil
}

// ChangeSetting sets one, for example "orbstack.cpu" to 8. The value nil is the default again.
func (c *Client) ChangeSetting(ctx context.Context, key string, value any) (*api.Setting, error) {
	answer, err := c.calls.ChangeSettingWithResponse(ctx, api.ChangeSettingJSONRequestBody{Key: key, Value: value})
	if err != nil {
		return nil, err
	}
	return answer.JSON200, nil
}

// Prompt returns what every coding agent in an orb is told.
func (c *Client) Prompt(ctx context.Context) (*api.Prompt, error) {
	answer, err := c.calls.GetPromptWithResponse(ctx)
	if err != nil {
		return nil, err
	}
	return answer.JSON200, nil
}

// SetPrompt changes what every coding agent in an orb is told.
func (c *Client) SetPrompt(ctx context.Context, text string) error {
	_, err := c.calls.SetPromptWithResponse(ctx, api.SetPromptJSONRequestBody{Text: text})
	return err
}

// ResetPrompt goes back to the prompt of the machine's configuration.
func (c *Client) ResetPrompt(ctx context.Context) error {
	_, err := c.calls.ResetPromptWithResponse(ctx)
	return err
}

// AgentPrompt returns what only one agent is told: "claude", "codex" or "opencode".
func (c *Client) AgentPrompt(ctx context.Context, agent string) (*api.Prompt, error) {
	answer, err := c.calls.GetAgentPromptWithResponse(ctx, api.GetAgentPromptParamsProvider(agent))
	if err != nil {
		return nil, err
	}
	return answer.JSON200, nil
}

// SetAgentPrompt changes what only that agent is told.
func (c *Client) SetAgentPrompt(ctx context.Context, agent, text string) error {
	_, err := c.calls.SetAgentPromptWithResponse(ctx, api.SetAgentPromptParamsProvider(agent), api.SetAgentPromptJSONRequestBody{Text: text})
	return err
}

// ResetAgentPrompt removes what only that agent is told.
func (c *Client) ResetAgentPrompt(ctx context.Context, agent string) error {
	_, err := c.calls.ResetAgentPromptWithResponse(ctx, api.ResetAgentPromptParamsProvider(agent))
	return err
}

// Schema returns the API's description, an OpenAPI document.
func (c *Client) Schema(ctx context.Context) (map[string]any, error) {
	answer, err := c.calls.GetSchemaWithResponse(ctx)
	if err != nil {
		return nil, err
	}
	return *answer.JSON200, nil
}
