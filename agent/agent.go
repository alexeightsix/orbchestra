// Package agent knows where each coding agent keeps its sessions and how it goes on with one.
// An agent is one type with the methods of Agent; list it in Agents, and moving and cloning
// work with it.
package agent

import (
	"fmt"
	"strings"
)

// Agents are the ones that can be moved.
var Agents = []Agent{Claude{}, Codex{}}

// Place is somewhere that agents ran: the host, or an orb.
type Place interface {
	// Run runs a command there, in the home folder, and returns what it prints.
	Run(command ...string) (string, error)
}

// Session is a conversation that an agent can go on with.
type Session struct {
	Agent  string `json:"agent" about:"Which coding agent it belongs to."`
	ID     string `json:"id" about:"What the agent calls it."`
	Folder string `json:"folder" about:"The project folder where the agent worked."`
	File   string `json:"file" about:"Where the agent keeps it, below the home folder."`
}

type Agent interface {
	Name() string
	// Sessions are all that the place has, the newest first.
	Sessions(Place) ([]Session, error)
	// Files are the names of what belongs to the session, in the folder that holds it.
	Files(Session) []string
	// FilesFolder is where they go, below the home folder, for a project that is in folder.
	FilesFolder(s Session, folder string) string
	// Processes are those of the place that are the agent working on the session.
	Processes(Place, Session) ([]int, error)
	// Resume is the command that goes on with the session; fork makes a new one from it.
	Resume(s Session, fork bool) []string
}

// Find returns the agent called name.
func Find(name string) (Agent, error) {
	var names []string
	for _, a := range Agents {
		if a.Name() == name {
			return a, nil
		}
		names = append(names, a.Name())
	}
	known := "supported: " + strings.Join(names, ", ")
	return nil, fmt.Errorf("%s is not supported yet (%s)", name, known)
}

// alive says which of the processes still run a program whose command has word in it. A
// process number may be used again for another program.
func alive(place Place, pids []int, word string) ([]int, error) {
	var found []int
	for _, pid := range pids {
		command, err := place.Run("sh", "-c", `ps -p "$1" -o command= 2>/dev/null; true`, "--", fmt.Sprint(pid))
		if err != nil {
			return nil, err
		}
		if strings.Contains(strings.ToLower(command), word) {
			found = append(found, pid)
		}
	}
	return found, nil
}
