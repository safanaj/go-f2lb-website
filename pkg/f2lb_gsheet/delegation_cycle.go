package f2lb_gsheet

import (
	"fmt"
	"strconv"

	"github.com/safanaj/go-f2lb/pkg/logging"
)

// google spreadsheet ranges
const delegationCycleSheet = "Delegation Cycle"

// the first row is the header
const delegationCycleRange = "A2:O"

type DelegationCycle struct {
	epoch              uint32
	topTicker          string
	topRemainingEpochs uint32
	activeTicker       string

	aqTopTicker          string
	aqTopRemainingEpochs uint32
}

func (m *DelegationCycle) GetRange() string {
	return fmt.Sprintf("%s!%s", delegationCycleSheet, delegationCycleRange)
}

func (m *DelegationCycle) GetActiveTicker() string { return m.activeTicker }
func (m *DelegationCycle) GetTopTicker() string    { return m.topTicker }

// columns (0-based) used from the Delegation Cycle sheet, range A2:O
const (
	delegCycleEpochCol       = 0  // A
	delegCycleTopTickerCol   = 4  // E
	delegCycleActiveTickerCol  = 6  // G
	delegCycleAqTopTickerCol = 14 // O
)

// cell returns the string at column col of a row, or an empty string when the row
// is shorter or the value is not a string: the sheets API trims trailing empty cells,
// so rows with different lengths must be handled safely.
func cell(row []interface{}, col int) string {
	if col >= len(row) {
		return ""
	}
	s, _ := row[col].(string)
	return s
}

// countRemaining returns how many consecutive rows, starting from the first one,
// have the given ticker at column col
func countRemaining(rows [][]interface{}, col int, ticker string) uint32 {
	log := logging.GetLogger()
	remaining := uint32(1)
	for _, v := range rows[1:] {
		if found := cell(v, col); found != ticker {
			log.V(3).Info("DelegationCycle.Refresh", "col", col, "ticker", ticker, "remaining", remaining, "found", found)
			break
		}
		remaining++
	}
	return remaining
}

func (m *DelegationCycle) Refresh(vr *ValueRange) {
	if vr == nil || len(vr.Values) < 2 {
		return
	}
	first := vr.Values[0]
	epochVal, _ := strconv.ParseUint(cell(first, delegCycleEpochCol), 10, 32)
	m.epoch = uint32(epochVal)
	m.topTicker = cell(first, delegCycleTopTickerCol)
	m.activeTicker = cell(first, delegCycleActiveTickerCol)
	m.topRemainingEpochs = countRemaining(vr.Values, delegCycleTopTickerCol, m.topTicker)

	if len(first) > delegCycleAqTopTickerCol {
		// process column O for the addon queue topTicker and remaining epochs
		m.aqTopTicker = cell(first, delegCycleAqTopTickerCol)
		m.aqTopRemainingEpochs = countRemaining(vr.Values, delegCycleAqTopTickerCol, m.aqTopTicker)
	}

	return
}
