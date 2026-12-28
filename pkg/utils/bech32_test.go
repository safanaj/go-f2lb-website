package utils

import "testing"

// Reference bech32 values below were cross-checked against the previous
// implementation (github.com/safanaj/cardano-go/bech32) to guarantee that the
// btcutil-based replacement produces byte-identical encodings.

func TestHexToBech32AndBack(t *testing.T) {
	tests := []struct {
		name   string
		hrp    string
		hex    string
		bech32 string
	}{
		{
			name:   "stake address (key hash)",
			hrp:    "stake",
			hex:    "1a2b3c4d5e6f8091a2b3c4d5e6f708192a3b4c5d6e7f90a1b2c3d4e5",
			bech32: "stake1rg4ncn27d7qfrg4ncn27dacgry4rknzadelepgdjc02w2a36f8z",
		},
		{
			name:   "pool id",
			hrp:    "pool",
			hex:    "4d5e6f8091a2b3c4d5e6f708192a3b4c5d6e7f90a1b2c3d4e5f60718",
			bech32: "pool1f40xlqy352euf40x7uypj23mf3wkulus5xev84897cr3sfx9f2z",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// hex -> bech32
			encoded, err := HexToBech32(tt.hrp, tt.hex)
			if err != nil {
				t.Fatalf("HexToBech32(%q, %q) error: %v", tt.hrp, tt.hex, err)
			}
			if encoded != tt.bech32 {
				t.Errorf("HexToBech32(%q, %q) = %q, want %q", tt.hrp, tt.hex, encoded, tt.bech32)
			}

			// bech32 -> hex
			decoded, err := Bech32ToHex(encoded)
			if err != nil {
				t.Fatalf("Bech32ToHex(%q) error: %v", encoded, err)
			}
			if decoded != tt.hex {
				t.Errorf("Bech32ToHex(%q) = %q, want %q", encoded, decoded, tt.hex)
			}

			// bech32 -> hex from the reference value as well
			decodedRef, err := Bech32ToHex(tt.bech32)
			if err != nil {
				t.Fatalf("Bech32ToHex(%q) error: %v", tt.bech32, err)
			}
			if decodedRef != tt.hex {
				t.Errorf("Bech32ToHex(%q) = %q, want %q", tt.bech32, decodedRef, tt.hex)
			}
		})
	}
}

func TestBech32InvalidInput(t *testing.T) {
	tests := []struct {
		name  string
		input string
	}{
		{
			name:  "corrupted checksum",
			input: "stake1rg4ncn27d7qfrg4ncn27dacgry4rknzadelepgdjc02w2a36f8q", // last checksum char z -> q
		},
		{
			name:  "corrupted data part",
			input: "stake1rg4ncn27d7qfrg4ncn27dacgry4rknzadelepgdjc02w2a37f8z", // data char 6 -> 7
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if _, err := Bech32ToHex(tt.input); err == nil {
				t.Errorf("Bech32ToHex(%q) unexpectedly succeeded, want error", tt.input)
			}
		})
	}
}
