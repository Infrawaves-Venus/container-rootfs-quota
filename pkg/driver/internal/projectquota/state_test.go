package projectquota

import "testing"

func TestNewState(t *testing.T) {
	state := NewState()
	if state == nil {
		t.Fatal("NewState() returned nil")
	}
	if state.NextProjectID != 1 {
		t.Errorf("NextProjectID = %d, want 1", state.NextProjectID)
	}
	if state.ScannedHomes == nil {
		t.Error("ScannedHomes is nil, want initialized map")
	}
	if len(state.ScannedHomes) != 0 {
		t.Errorf("ScannedHomes has %d entries, want 0", len(state.ScannedHomes))
	}
}

func TestUpdateMinProjectID(t *testing.T) {
	tests := []struct {
		name      string
		initial   uint32
		projectID uint32
		want      uint32
	}{
		{
			name:      "project id at boundary advances next",
			initial:   1,
			projectID: 1,
			want:      2,
		},
		{
			name:      "project id above next advances past it",
			initial:   1,
			projectID: 10,
			want:      11,
		},
		{
			name:      "project id below next leaves it unchanged",
			initial:   20,
			projectID: 5,
			want:      20,
		},
		{
			name:      "project id one below next leaves it unchanged",
			initial:   6,
			projectID: 5,
			want:      6,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			state := NewState()
			state.NextProjectID = tt.initial
			state.UpdateMinProjectID(tt.projectID)
			if state.NextProjectID != tt.want {
				t.Errorf("NextProjectID = %d, want %d", state.NextProjectID, tt.want)
			}
		})
	}
}
