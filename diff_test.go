package flatread

import (
	"encoding/binary"
	"math"
	"testing"
)

// mutated copies the sample and applies one edit, so each test changes exactly
// the thing it is about and the layout stays valid.
func mutated(edit func(b []byte)) []byte {
	b := append([]byte(nil), sample()...)
	edit(b)
	return b
}

func diffOf(t *testing.T, a, b []byte) []Change {
	t.Helper()
	ra, err := Root(a)
	if err != nil {
		t.Fatalf("Root(a): %v", err)
	}
	rb, err := Root(b)
	if err != nil {
		t.Fatalf("Root(b): %v", err)
	}
	return Diff(ra, rb)
}

func TestDiffFindsNothingWhenIdentical(t *testing.T) {
	if got := diffOf(t, sample(), sample()); got != nil {
		t.Errorf("Diff of two identical buffers = %v, want nil", got)
	}
}

func TestDiffReportsSlotPaths(t *testing.T) {
	tests := []struct {
		name string
		edit func(b []byte)
		path string
		a, b string
	}{
		{
			name: "scalar in the root",
			edit: func(b []byte) { binary.LittleEndian.PutUint32(b[rootPos+4:], 9999) },
			path: "4", a: "4242", b: "9999",
		},
		{
			name: "string contents",
			edit: func(b []byte) { copy(b[strPos+4:], "world") },
			path: "6", a: `"hello"`, b: `"world"`,
		},
		{
			name: "a field of a nested table",
			edit: func(b []byte) { binary.LittleEndian.PutUint32(b[nestPos+4:], 8) },
			path: "10.4", a: "7", b: "8",
		},
		{
			name: "an element of a table vector",
			edit: func(b []byte) { binary.LittleEndian.PutUint32(b[elem0Pos+4:], 12) },
			path: "12[0].4", a: "11", b: "12",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := diffOf(t, sample(), mutated(tt.edit))
			if len(got) != 1 {
				t.Fatalf("Diff = %v, want exactly one change", got)
			}
			if got[0].Path != tt.path || got[0].A != tt.a || got[0].B != tt.b {
				t.Errorf("Diff = %+v, want path %q %q -> %q", got[0], tt.path, tt.a, tt.b)
			}
		})
	}
}

// A slot present on one side only is the case a naive walk misses, because it
// iterates one buffer's slots and never sees what the other has.
func TestDiffReportsSlotsPresentOnOneSideOnly(t *testing.T) {
	// Zeroing the vtable entry makes slot 4 absent without moving anything.
	dropped := mutated(func(b []byte) { binary.LittleEndian.PutUint16(b[rootVT+4:], 0) })

	got := diffOf(t, sample(), dropped)
	if len(got) != 1 {
		t.Fatalf("Diff = %v, want exactly one change", got)
	}
	if got[0].Path != "4" || got[0].A != "4242" || got[0].B != "" {
		t.Errorf("Diff = %+v, want slot 4 going absent", got[0])
	}

	// And the other way round, so the union of slots is really a union.
	back := diffOf(t, dropped, sample())
	if len(back) != 1 || back[0].A != "" || back[0].B != "4242" {
		t.Errorf("reversed Diff = %v, want slot 4 appearing", back)
	}
}

func TestChangeStringShowsAbsent(t *testing.T) {
	if got := (Change{Path: "4", A: "1"}).String(); got != "4              1 -> (absent)" {
		t.Errorf("String() = %q", got)
	}
	if got := (Change{Path: "4", B: "1"}).String(); got != "4              (absent) -> 1" {
		t.Errorf("String() = %q", got)
	}
}

// Diff must survive a buffer whose field points back at its own table, the same
// way the dumper does.
func TestDiffTerminatesOnACycle(t *testing.T) {
	a, err := Root(selfReferential())
	if err != nil {
		t.Fatalf("Root: %v", err)
	}
	b, err := Root(selfReferential())
	if err != nil {
		t.Fatalf("Root: %v", err)
	}
	// The assertion is that this returns at all.
	_ = Diff(a, b)
}

// bytesField builds a root table whose only field, slot 4, is a byte vector.
func bytesField(payload []byte) []byte {
	b := make([]byte, 24, 24+len(payload))
	binary.LittleEndian.PutUint32(b[0:], 12) // root
	binary.LittleEndian.PutUint16(b[4:], 6)  // vtable size
	binary.LittleEndian.PutUint16(b[6:], 8)  // table size
	binary.LittleEndian.PutUint16(b[8:], 4)  // slot 4 -> table+4
	binary.LittleEndian.PutUint32(b[12:], 8) // back to the vtable
	binary.LittleEndian.PutUint32(b[16:], 4) // -> vector
	binary.LittleEndian.PutUint32(b[20:], uint32(len(payload)))
	return append(b, payload...)
}

// The preview in a change is short, and two vectors that only differ past it
// must still come out as different.
func TestDiffComparesByteVectorsPastThePreview(t *testing.T) {
	fill := func(n int, head ...byte) []byte {
		p := make([]byte, n)
		for i := range p {
			p[i] = 0xc8
		}
		copy(p, head)
		return p
	}
	// 12346 is the RoaringBitmap cookie.
	roaring := fill(40, 0x3a, 0x30, 0, 0)

	tests := []struct {
		name    string
		payload []byte
		at      int
		a, b    string
	}{
		{"past the preview", fill(40), 20, "40 bytes, at 20: c8c8c8c8c8c8c8c8...", "40 bytes, at 20: 01c8c8c8c8c8c8c8..."},
		{"last byte", fill(40), 39, "40 bytes, at 39: c8", "40 bytes, at 39: 01"},
		{"inside the preview", fill(40), 2, "40 bytes c8c8c8c8c8c8c8c8...", "40 bytes c8c801c8c8c8c8c8..."},
		{"roaring", roaring, 20, "40 bytes, at 20: c8c8c8c8c8c8c8c8...", "40 bytes, at 20: 01c8c8c8c8c8c8c8..."},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			edited := append([]byte(nil), tt.payload...)
			edited[tt.at] = 1

			got := diffOf(t, bytesField(tt.payload), bytesField(edited))
			if len(got) != 1 {
				t.Fatalf("Diff = %v, want exactly one change", got)
			}
			if got[0].Path != "4" || got[0].A != tt.a || got[0].B != tt.b {
				t.Errorf("Diff = %+v, want slot 4 %q -> %q", got[0], tt.a, tt.b)
			}
			if same := diffOf(t, bytesField(tt.payload), bytesField(tt.payload)); same != nil {
				t.Errorf("Diff of equal vectors = %v, want nil", same)
			}
		})
	}
}

// Slot 4 is 8 bytes wide, slots 6 and 8 are single bytes next to each other,
// and slot 10 is a 12-byte struct.
func TestDiffReadsInlineFieldsAtTheirOwnWidth(t *testing.T) {
	const table = 20
	base := make([]byte, table+28)
	binary.LittleEndian.PutUint32(base[0:], table)
	binary.LittleEndian.PutUint16(base[8:], 12)  // vtable size
	binary.LittleEndian.PutUint16(base[10:], 28) // table size
	binary.LittleEndian.PutUint16(base[12:], 4)
	binary.LittleEndian.PutUint16(base[14:], 12)
	binary.LittleEndian.PutUint16(base[16:], 13)
	binary.LittleEndian.PutUint16(base[18:], 16)
	binary.LittleEndian.PutUint32(base[table:], table-8)
	binary.LittleEndian.PutUint64(base[table+4:], math.Float64bits(1))
	base[table+12], base[table+13] = 3, 4
	for i := 0; i < 3; i++ {
		binary.LittleEndian.PutUint32(base[table+16+4*i:], math.Float32bits(1.5))
	}

	tests := []struct {
		name       string
		edit       func(b []byte)
		path, a, b string
	}{
		{
			name: "upper half of a double",
			edit: func(b []byte) { binary.LittleEndian.PutUint64(b[table+4:], math.Float64bits(2)) },
			path: "4", a: "4607182418800017408", b: "4611686018427387904",
		},
		{
			name: "one of two adjacent bytes",
			edit: func(b []byte) { b[table+13] = 5 },
			path: "8", a: "4", b: "5",
		},
		{
			name: "end of a struct",
			edit: func(b []byte) { binary.LittleEndian.PutUint32(b[table+24:], math.Float32bits(2.5)) },
			path: "10", a: "struct 0000c03f0000c03f0000c03f", b: "struct 0000c03f0000c03f00002040",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			edited := append([]byte(nil), base...)
			tt.edit(edited)
			got := diffOf(t, base, edited)
			if len(got) != 1 {
				t.Fatalf("Diff = %v, want exactly one change", got)
			}
			if got[0].Path != tt.path || got[0].A != tt.a || got[0].B != tt.b {
				t.Errorf("Diff = %+v, want slot %s %q -> %q", got[0], tt.path, tt.a, tt.b)
			}
		})
	}
}
