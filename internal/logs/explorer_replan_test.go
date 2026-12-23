package logs

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v4"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/spacelift-io/spacectl/client/session"
	"github.com/spacelift-io/spacectl/client/structs"
	"github.com/spacelift-io/spacectl/internal/cmd/authenticated"
)

// A targeted replan brings the run back to planning and unconfirmed. The second
// pass has to be reported too, with its own logs.
func TestRunFilteredStatesAfterReplan(t *testing.T) {
	transition := func(state string, version, timestamp int, hasLogs, terminal bool) map[string]any {
		return map[string]any{
			"state": state, "stateVersion": version, "timestamp": timestamp, "hasLogs": hasLogs, "terminal": terminal,
		}
	}

	// The API returns the newest transition first.
	beforeReplan := []map[string]any{
		transition("UNCONFIRMED", 1, 30, false, false),
		transition("PLANNING", 1, 20, true, false),
		transition("QUEUED", 1, 10, false, false),
	}
	afterReplan := append([]map[string]any{
		transition("FINISHED", 1, 80, false, true),
		transition("UNCONFIRMED", 2, 70, false, false),
		transition("PLANNING", 2, 60, true, false),
		transition("REPLAN_REQUESTED", 1, 50, false, false),
	}, beforeReplan...)

	// The history is polled, so the same transitions are returned more than once.
	histories := [][]map[string]any{beforeReplan, beforeReplan, afterReplan}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Query     string         `json:"query"`
			Variables map[string]any `json:"variables"`
		}
		assert.NoError(t, json.NewDecoder(r.Body).Decode(&req))

		run := map[string]any{}
		if strings.Contains(req.Query, "logs(") {
			run["logs"] = map[string]any{
				"exists":   true,
				"finished": true,
				"messages": []map[string]any{{"message": fmt.Sprintf("logs of plan %v\n", req.Variables["stateVersion"])}},
			}
		} else {
			run["history"] = histories[0]
			if len(histories) > 1 {
				histories = histories[1:]
			}
		}

		assert.NoError(t, json.NewEncoder(w).Encode(map[string]any{
			"data": map[string]any{"stack": map[string]any{"run": run}},
		}))
	}))
	t.Cleanup(srv.Close)

	token, err := jwt.NewWithClaims(jwt.SigningMethodHS256, jwt.RegisteredClaims{
		Audience:  jwt.ClaimStrings{srv.URL},
		ExpiresAt: jwt.NewNumericDate(time.Now().Add(time.Hour)),
	}).SignedString([]byte("test"))
	require.NoError(t, err)

	t.Setenv("HOME", t.TempDir())
	t.Setenv(session.EnvSpaceliftAPIToken, token)

	_, err = authenticated.Ensure(t.Context(), nil)
	require.NoError(t, err)

	var states []structs.RunState
	explorer := NewStackExplorer("test-stack", "test-run", WithActionOnRunState(func(state structs.RunState, _, _ string) error {
		states = append(states, state)
		return nil
	}))

	sink := make(chan string, 20)
	last, err := explorer.RunFilteredStates(t.Context(), sink)
	require.NoError(t, err)
	close(sink)

	var logs []string
	for line := range sink {
		if strings.HasPrefix(line, "logs of") {
			logs = append(logs, line)
		}
	}

	assert.Equal(t, structs.RunState("FINISHED"), last.State)
	assert.Equal(t, []string{"logs of plan 1\n", "logs of plan 2\n"}, logs)
	assert.Equal(t, []structs.RunState{
		"QUEUED", "PLANNING", "UNCONFIRMED", "REPLAN_REQUESTED", "PLANNING", "UNCONFIRMED", "FINISHED",
	}, states)
}
