package f2lb_gsheet

import "testing"

func strRow(vals ...string) []interface{} {
	row := make([]interface{}, len(vals))
	for i, v := range vals {
		row[i] = v
	}
	return row
}

// rows padded up to n columns with empty strings
func pad(row []interface{}, n int) []interface{} {
	for len(row) < n {
		row = append(row, "")
	}
	return row
}

func TestDelegationCycleRefreshShortRows(t *testing.T) {
	// first row has the full A:O range, the next one is trimmed by the sheets API
	// after column H (8 values), like in the panic "index out of range [14] with length 8"
	values := [][]interface{}{
		pad(strRow("580", "", "", "", "TOP", "", "ACT"), 15),
		pad(strRow("581", "", "", "", "TOP", "", "ACT"), 15),
		strRow("582", "", "", "", "OTHER", "", "X"),
		pad(strRow("583", "", "", "", "OTHER", "", "X"), 15),
	}
	values[0][14] = "AQTOP"
	values[1][14] = "AQTOP"
	values[3][14] = "AQOTHER"

	m := &DelegationCycle{}
	m.Refresh(&ValueRange{Values: values})

	if m.epoch != 580 {
		t.Errorf("epoch = %d, want 580", m.epoch)
	}
	if m.topTicker != "TOP" {
		t.Errorf("topTicker = %q, want TOP", m.topTicker)
	}
	if m.activeTicker != "ACT" {
		t.Errorf("activeTicker = %q, want ACT", m.activeTicker)
	}
	if m.topRemainingEpochs != 2 {
		t.Errorf("topRemainingEpochs = %d, want 2", m.topRemainingEpochs)
	}
	if m.aqTopTicker != "AQTOP" {
		t.Errorf("aqTopTicker = %q, want AQTOP", m.aqTopTicker)
	}
	// the short row counts as "different ticker" for column O
	if m.aqTopRemainingEpochs != 2 {
		t.Errorf("aqTopRemainingEpochs = %d, want 2", m.aqTopRemainingEpochs)
	}
}

func TestDelegationCycleRefreshFirstRowWithoutColumnO(t *testing.T) {
	values := [][]interface{}{
		strRow("580", "", "", "", "TOP", "", "ACT"),
		strRow("581", "", "", "", "TOP", "", "ACT"),
		strRow("582", "", "", "", "OTHER", "", "X"),
	}

	m := &DelegationCycle{}
	m.Refresh(&ValueRange{Values: values})

	if m.topRemainingEpochs != 2 {
		t.Errorf("topRemainingEpochs = %d, want 2", m.topRemainingEpochs)
	}
	// column O missing on the first row: aq values are left untouched
	if m.aqTopTicker != "" || m.aqTopRemainingEpochs != 0 {
		t.Errorf("aq values = %q/%d, want untouched empty values", m.aqTopTicker, m.aqTopRemainingEpochs)
	}
}

func TestDelegationCycleRefreshEmptyOrNil(t *testing.T) {
	m := &DelegationCycle{}
	m.Refresh(nil)
	m.Refresh(&ValueRange{})
	m.Refresh(&ValueRange{Values: [][]interface{}{strRow("580")}})
	if m.epoch != 0 || m.topTicker != "" || m.topRemainingEpochs != 0 {
		t.Errorf("expected zero values, got %+v", *m)
	}
}
