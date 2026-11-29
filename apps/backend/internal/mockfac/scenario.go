package mockfac

import (
	"errors"
	"fmt"
	"net/http"

	"github.com/gin-gonic/gin"
)

// Scenario names the mock's behaviour for fault tests (D-35, testing.md §5.1).
type Scenario string

// ScenarioOK is normal verify and settle. It is the only scenario so far; the faults (verify_5xx, settle_5xx,
// settle_timeout, settle_lost_response) come with the fault tests in M2.
const ScenarioOK Scenario = "ok"

// ErrUnknownScenario is returned by ParseScenario for a name the mock does not implement.
var ErrUnknownScenario = errors.New("unknown scenario")

// ParseScenario returns the scenario called name. Pure.
func ParseScenario(name string) (Scenario, error) {
	switch s := Scenario(name); s {
	case ScenarioOK:
		return s, nil
	}
	return "", fmt.Errorf("%w %.32q (known: %s)", ErrUnknownScenario, name, ScenarioOK)
}

// ScenarioRequest is the body of POST /_scenario (testing.md §5.1). Count is how many calls the scenario
// applies to before reverting to ok; 0 means until changed.
type ScenarioRequest struct {
	Name  string `json:"name"`
	Count int    `json:"count"`
}

// SetScenario switches the mock's behaviour. TODO(M2): the fault scenarios consume Count per call and
// revert to ok; with only ok there is nothing to apply.
func (f *Facilitator) SetScenario(s Scenario, count int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.scenario, f.scenarioCount = s, count
}

// Scenario returns the current scenario and its remaining call count.
func (f *Facilitator) Scenario() (Scenario, int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.scenario, f.scenarioCount
}

// setScenario handles POST /_scenario. Unknown keys, unknown names and negative counts are 400 so a typo
// in a fault test fails loudly instead of running the happy path.
func (h *handler) setScenario(c *gin.Context) {
	var req ScenarioRequest
	dec := jsonDecoder(c)
	dec.DisallowUnknownFields()
	if err := dec.Decode(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid_body", "message": err.Error()})
		return
	}
	s, err := ParseScenario(req.Name)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "unknown_scenario", "message": err.Error()})
		return
	}
	if req.Count < 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid_count", "message": "count must be >= 0"})
		return
	}
	h.fac.SetScenario(s, req.Count)
	c.JSON(http.StatusOK, ScenarioRequest{Name: string(s), Count: req.Count})
}
