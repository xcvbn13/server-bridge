package proto

import "testing"

func TestNormalizeTerminalSize(t *testing.T) {
	cases := []struct {
		cols, rows         int
		wantCols, wantRows int
	}{
		{0, 0, DefaultTerminalCols, DefaultTerminalRows},
		{80, 24, 80, 24},
		{5, 2, MinTerminalCols, MinTerminalRows},
		{999, 999, MaxTerminalCols, MaxTerminalRows},
	}
	for _, c := range cases {
		cols, rows := NormalizeTerminalSize(c.cols, c.rows)
		if cols != c.wantCols || rows != c.wantRows {
			t.Fatalf("NormalizeTerminalSize(%d,%d) = %d,%d; want %d,%d", c.cols, c.rows, cols, rows, c.wantCols, c.wantRows)
		}
	}
}
