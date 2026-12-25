// This program gives each open Linear ticket with the label "orb" a machine of its own (an orb),
// with Claude Code working on the ticket. When the ticket is closed, its orb is deleted an hour
// later.
//
//	cd examples/linear
//	go generate                  # makes the client of the Orbchestra API: orbs.gen.go
//	LINEAR_API_KEY=lin_api_... go run .
//	orbs shell linear-eng-123    # watch the agent, or help it
//
// Whoever can add the label or edit such a ticket tells the agent what to do, with every login
// that your orbs have. Keep the label to people you trust with that.
//
// The ticket has to say which repository it is about, unless your `orbs prompt` does.
// What the agent doesn't push is lost with its orb. To keep one, first remove the label, then
// run `orbs gc linear-eng-123 --cancel`.
//
// It is a sketch. A real one also reads more than the first 50 tickets, waits longer when Linear
// says it is asked too often, tries again when the agent didn't start, and has Linear call it (a
// webhook) if it has a public address, instead of asking every minute.
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"strings"
	"time"
)

// The client comes from the API's description. Its code is not in the repository.
//
//go:generate go run github.com/oapi-codegen/oapi-codegen/v2/cmd/oapi-codegen@v2.9.0 -package main -generate types,client -o orbs.gen.go ../../docs/openapi.json

func main() {
	ctx := context.Background()
	orbs := connectToOrbs()
	for {
		tickets, err := ticketsWithLabel(ctx, "orb")
		if err != nil {
			log.Print("can't read the tickets: ", err)
		}
		for _, ticket := range tickets {
			if err := update(ctx, orbs, ticket); err != nil {
				log.Printf("%s: %v", ticket.Identifier, err)
			}
		}
		time.Sleep(time.Minute)
	}
}

// update makes, marks or keeps the ticket's orb, whichever the ticket needs now.
func update(ctx context.Context, orbs *Orbs, ticket Ticket) error {
	orb, err := orbs.get(ctx, ticket.orbName())
	if isNotFound(err) {
		if ticket.isClosed() {
			return nil
		}
		return startAgent(ctx, orbs, ticket)
	}
	if err != nil {
		return err
	}

	willBeDeleted := orb.GcAt != nil
	if ticket.isClosed() && !willBeDeleted {
		return orbs.deleteIn(ctx, orb.Name, time.Hour)
	}
	if !ticket.isClosed() && willBeDeleted { // it was opened again
		return orbs.keep(ctx, orb.Name)
	}
	return nil
}

// startAgent makes the orb and returns when the agent has begun.
func startAgent(ctx context.Context, orbs *Orbs, ticket Ticket) error {
	log.Printf("%s: making %s", ticket.Identifier, ticket.orbName())
	orb, err := orbs.create(ctx, ticket.orbName())
	if err != nil {
		return err
	}
	task := fmt.Sprintf(`Work on the ticket below. Commit your work and push it to a new branch:
this machine is deleted when the ticket is closed.

%s: %s
%s

%s`, ticket.Identifier, ticket.Title, ticket.URL, ticket.Description)
	return orbs.startInShell(ctx, orb.Name, "claude", task)
}

// Ticket is an issue, with the names that Linear's API has for its fields.
type Ticket struct {
	Identifier  string // such as ENG-123
	Title       string
	Description string
	URL         string
	State       struct{ Type string }
}

// orbName starts with "linear-", so that no orb you made yourself is taken for a ticket's.
func (ticket Ticket) orbName() string {
	return "linear-" + strings.ToLower(ticket.Identifier)
}

func (ticket Ticket) isClosed() bool {
	switch ticket.State.Type {
	case "completed", "canceled", "duplicate":
		return true
	}
	return false
}

const ticketsQuery = `query($label: String!) {
	issues(filter: { labels: { name: { eq: $label } } }) {
		nodes { identifier title description url state { type } }
	}
}`

func ticketsWithLabel(ctx context.Context, label string) ([]Ticket, error) {
	question, err := json.Marshal(map[string]any{
		"query":     ticketsQuery,
		"variables": map[string]string{"label": label},
	})
	if err != nil {
		return nil, err
	}
	request, err := http.NewRequestWithContext(ctx, "POST", "https://api.linear.app/graphql", bytes.NewReader(question))
	if err != nil {
		return nil, err
	}
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Authorization", os.Getenv("LINEAR_API_KEY"))
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		return nil, err
	}
	defer response.Body.Close()

	var answer struct {
		Data   struct{ Issues struct{ Nodes []Ticket } }
		Errors []struct{ Message string }
	}
	if err := json.NewDecoder(response.Body).Decode(&answer); err != nil {
		return nil, fmt.Errorf("%s: %w", response.Status, err)
	}
	if len(answer.Errors) > 0 {
		return nil, errors.New(answer.Errors[0].Message)
	}
	return answer.Data.Issues.Nodes, nil
}
