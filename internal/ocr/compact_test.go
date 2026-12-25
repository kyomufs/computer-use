package ocr

import "testing"

func TestResultCompact(t *testing.T) {
	full := Result{
		Text: "hello",
		Blocks: []Block{{
			Confidence: 90,
			Lines: []Line{{
				Text:       "hello",
				Confidence: 90,
				Words:      []Word{{Text: "hello", Confidence: 90}},
			}},
		}},
	}
	c := full.Compact()
	if c.Text != "hello" || len(c.Blocks) != 0 || len(c.Lines) != 1 {
		t.Fatalf("compact result wrong: %+v", c)
	}
	if c.Lines[0].Text != "hello" || len(c.Lines[0].Words) != 0 {
		t.Fatalf("compact lines wrong: %+v", c.Lines[0])
	}
	if len(full.Blocks) != 1 || len(full.Blocks[0].Lines[0].Words) != 1 {
		t.Fatal("Compact must not mutate original result")
	}
}
