package mockfac

import (
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/gin-gonic/gin"
)

// Scenario names the mock's behaviour for fault tests (D-35, testing.md §5.1).
type Scenario string

const (
	ScenarioOK                 Scenario = "ok"
	ScenarioVerify5xx          Scenario = "verify_5xx"
	ScenarioSettle5xx          Scenario = "settle_5xx"
	ScenarioSettleTimeout      Scenario = "settle_timeout"
	ScenarioSettleLostResponse Scenario = "settle_lost_response"
)

// ErrUnknownScenario is returned by ParseScenario for a name the mock does not implement.
var ErrUnknownScenario = errors.New("unknown scenario")

// ParseScenario returns the scenario called name. Pure.
func ParseScenario(name string) (Scenario, error) {
	switch s := Scenario(name); s {
	case ScenarioOK, ScenarioVerify5xx, ScenarioSettle5xx, ScenarioSettleTimeout, ScenarioSettleLostResponse:
		return s, nil
	}
	return "", fmt.Errorf("%w %.32q", ErrUnknownScenario, name)
}

// ScenarioRequest is the body of POST /_scenario (testing.md §5.1). Count is how many
// matching calls get the fault before reverting to ok. Zero means until changed.
type ScenarioRequest struct {
	Name  string `json:"name"`
	Count int    `json:"count"`
	Payer string `json:"payer,omitempty"`
}

// SetScenario switches the mock's behaviour for subsequent requests.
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

// takeScenario atomically consumes one fault for the current endpoint.
func (f *Facilitator) takeScenario(applicable ...Scenario) Scenario {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, candidate := range applicable {
		if f.scenario != candidate {
			continue
		}
		if f.scenarioCount > 0 {
			f.scenarioCount--
			if f.scenarioCount == 0 {
				f.scenario = ScenarioOK
			}
		}
		return candidate
	}
	return ScenarioOK
}

// armPayerLoss records an expiring, single-use fault for a dedicated payer.
func (f *Facilitator) armPayerLoss(payer common.Address) {
	f.mu.Lock()
	defer f.mu.Unlock()
	now := f.clock.Now()
	for id, expires := range f.lostByPayer {
		if !now.Before(expires) {
			delete(f.lostByPayer, id)
		}
	}
	if f.lostByPayer == nil {
		f.lostByPayer = make(map[common.Address]time.Time)
	}
	f.lostByPayer[payer] = now.Add(2 * time.Minute)
}

func (f *Facilitator) takePayerLoss(payer common.Address) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	expires, present := f.lostByPayer[payer]
	delete(f.lostByPayer, payer)
	return present && f.clock.Now().Before(expires)
}

// setScenario handles POST /_scenario. Unknown keys, unknown names and negative counts are 400 so a typo
// in a fault test fails loudly instead of running the happy path.
func (h *handler) setScenario(c *gin.Context) {
	var req ScenarioRequest
	if err := decodeJSON(c, &req, true); err != nil {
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
	if req.Payer != "" {
		if s != ScenarioSettleLostResponse || req.Count != 1 || !common.IsHexAddress(req.Payer) {
			c.JSON(http.StatusBadRequest, gin.H{"error": "invalid_payer_scenario"})
			return
		}
		h.fac.armPayerLoss(common.HexToAddress(req.Payer))
	} else {
		h.fac.SetScenario(s, req.Count)
	}
	c.JSON(http.StatusOK, req)
}
