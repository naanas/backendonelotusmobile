package patients

import "testing"

func TestSimilarity(t *testing.T) {
	if s := Similarity("Rina Setiawati", "rina  setiawati"); s != 1 {
		t.Fatalf("sama beda huruf besar: %v", s)
	}
	// pg_trgm: similarity('word','words') = 0.5714286 (4/7)
	if s := Similarity("word", "words"); s < 0.571 || s > 0.572 {
		t.Fatalf("word/words: %v", s)
	}
	if s := Similarity("Budi", "Andi"); s >= 0.9 {
		t.Fatalf("beda nama dianggap sama: %v", s)
	}
}
