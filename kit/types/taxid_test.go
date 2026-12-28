package types

import (
	"bytes"
	"encoding/json"
	"fmt"
	"log/slog"
	"strings"
	"testing"
)

// The numbers are the made-up ones the documentation of each id uses.
const (
	exampleCPF          = "111.444.777-35"
	exampleCNPJ         = "11.222.333/0001-81"
	exampleAlphanumeric = "12.ABC.345/01DE-35" // Receita Federal's own example
)

func TestParseTaxID(t *testing.T) {
	for in, want := range map[string]struct {
		typ    TaxIDType
		value  string
		masked string
	}{
		exampleCPF:           {CPF, "11144477735", "***.***.*77-35"},
		"111 444 777-35":     {CPF, "11144477735", "***.***.*77-35"},
		exampleCNPJ:          {CNPJ, "11222333000181", "**.***.***/0001-81"},
		"11222333000181":     {CNPJ, "11222333000181", "**.***.***/0001-81"},
		exampleAlphanumeric:  {CNPJ, "12ABC34501DE35", "**.***.***/01DE-35"},
		"12abc34501de35":     {CNPJ, "12ABC34501DE35", "**.***.***/01DE-35"},
		"00.000.000/0001-91": {CNPJ, "00000000000191", "**.***.***/0001-91"},
	} {
		id, err := ParseTaxID(in)
		if err != nil {
			t.Errorf("ParseTaxID(%q): %v", in, err)
			continue
		}
		if id.Type() != want.typ || id.Reveal() != want.value || id.Masked() != want.masked {
			t.Errorf("ParseTaxID(%q) = %s %s %s, want %+v", in, id.Type(), id.Reveal(), id.Masked(), want)
		}
	}

	for name, in := range map[string]string{
		"empty":                    "",
		"only punctuation":         "...",
		"wrong first digit":        "111.444.777-45",
		"wrong second digit":       "111.444.777-36",
		"cnpj, wrong first digit":  "11.222.333/0001-91",
		"cnpj, wrong second digit": "11.222.333/0001-82",
		"alphanumeric, wrong":      "12.ABC.345/01DE-36",
		"alphanumeric, swapped":    "12.ACB.345/01DE-35",
		"repeated cpf":             "000.000.000-00",
		"repeated cnpj":            "11.111.111/1111-11",
		"too short":                "1114447773",
		"in between":               "111444777351",
		"too long":                 "112223330001811",
		"letters in a cpf":         "A1144477735",
		"letters as check digits":  "12ABC34501DEAB",
		"not ascii":                "１１１４４４７７７３５",
		"symbols":                  "111#444#777#35",
	} {
		_, err := ParseTaxID(in)
		if err == nil {
			t.Errorf("%s: %q was accepted", name, in)
		} else if in != "" && strings.Contains(err.Error(), in) {
			t.Errorf("%s: the error repeats the value", name)
		}
	}
}

// Changing any one character breaks the check digits.
func TestEveryCharacterCounts(t *testing.T) {
	for _, valid := range []string{"11144477735", "11222333000181", "12ABC34501DE35"} {
		for i := range valid {
			for c := byte('0'); c <= '9'; c++ {
				if c == valid[i] {
					continue
				}
				changed := valid[:i] + string(rune(c)) + valid[i+1:]
				_, err := ParseTaxID(changed)
				// A letter and a digit 11 or 22 apart weigh the same.
				if err == nil && valid[i] <= '9' {
					t.Errorf("%s passes as well as %s", changed, valid)
				}
			}
		}
	}
}

func TestNeverPrintsWhole(t *testing.T) {
	id, err := ParseTaxID(exampleCPF)
	if err != nil {
		t.Fatal(err)
	}
	holder := struct{ TaxID TaxID }{id}
	encoded, err := json.Marshal(holder)
	if err != nil {
		t.Fatal(err)
	}
	var logged bytes.Buffer
	slog.New(slog.NewTextHandler(&logged, nil)).InfoContext(t.Context(), "x", slog.Any("id", id), slog.Any("holder", holder))
	for _, out := range []string{
		fmt.Sprint(id), fmt.Sprintf("%v %+v %#v %s %q %x %d", id, id, id, id, id, id, id),
		fmt.Sprintf("%v %+v %#v", holder, &holder, holder), string(encoded), logged.String(),
	} {
		if strings.Contains(out, "111444") || strings.Contains(out, "111.444") || strings.Contains(out, "3131") {
			t.Errorf("printed whole: %s", out)
		}
	}
}
