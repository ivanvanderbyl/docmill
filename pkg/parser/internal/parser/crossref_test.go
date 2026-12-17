package parser

import "testing"

// LastKey is cached across inserts, so it must track every way an entry can
// appear or disappear.
func TestCrossRefTableLastKey(t *testing.T) {
	table := NewCrossRefTable()
	steps := []struct {
		name  string
		apply func()
		want  uint32
	}{
		{
			name: "normal entry",
			apply: func() {
				table.AddNormal(7, 0, false, 100)
			},
			want: 7,
		},
		{
			name: "lower entry keeps the maximum",
			apply: func() {
				table.SetFree(3, 0)
			},
			want: 7,
		},
		{
			name: "compressed entry inside a higher-numbered stream",
			apply: func() {
				table.AddCompressed(9, 12, 0)
			},
			want: 12,
		},
		{
			// The insert lands while the cached maximum is stale, so it must
			// not mark the cache current.
			name: "trimming then inserting below the old maximum",
			apply: func() {
				table.SetObjectMapSize(6)
				table.AddNormal(4, 0, false, 200)
			},
			want: 5,
		},
		{
			name: "free entry above the maximum",
			apply: func() {
				table.SetFree(20, 0)
			},
			want: 20,
		},
	}

	for _, step := range steps {
		step.apply()
		if got := table.LastKey(); got != step.want {
			t.Fatalf("%s: LastKey = %d, want %d", step.name, got, step.want)
		}
	}
}
