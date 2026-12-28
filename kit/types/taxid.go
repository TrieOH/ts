package types

import (
	"errors"
	"fmt"
	"log/slog"
	"strings"
)

// TaxIDType is which of the two Brazilian tax ids a TaxID is: a person's CPF or
// a company's CNPJ.
type TaxIDType string

const (
	CPF  TaxIDType = "cpf"
	CNPJ TaxIDType = "cnpj"
)

const (
	cpfLen  = 11
	cnpjLen = 14
)

// ErrInvalidTaxID says nothing of the value.
var ErrInvalidTaxID = errors.New("not a CPF or a CNPJ")

// TaxID is a CPF or a CNPJ whose check digits are right. It prints masked
// however it's formatted, logged or encoded. The zero value is no id.
type TaxID struct{ value string }

// ParseTaxID reads a CPF or a CNPJ, with or without punctuation. The type follows
// from the length. A CNPJ may have letters in its first 12 characters, as
// the ones issued since July 2026 do.
func ParseTaxID(s string) (TaxID, error) {
	value := strings.Map(func(r rune) rune {
		if strings.ContainsRune("./- ", r) {
			return -1
		}
		return r
	}, strings.ToUpper(strings.TrimSpace(s)))

	if value != "" && strings.Trim(value, value[:1]) == "" {
		return TaxID{}, ErrInvalidTaxID // one digit repeated: its check digits add up, and nobody has it
	}
	for i := range len(value) {
		digit := value[i] >= '0' && value[i] <= '9'
		letter := value[i] >= 'A' && value[i] <= 'Z' && len(value) == cnpjLen && i < cnpjLen-2
		if !digit && !letter {
			return TaxID{}, ErrInvalidTaxID
		}
	}
	var heaviest int
	switch len(value) {
	case cpfLen:
		heaviest = cpfLen // the weights grow up to the first digit
	case cnpjLen:
		heaviest = 9 // and start over at 2 after 9
	default:
		return TaxID{}, ErrInvalidTaxID
	}
	base := value[:len(value)-2]
	first := checkDigit(base, heaviest)
	if value != base+first+checkDigit(base+first, heaviest) {
		return TaxID{}, ErrInvalidTaxID
	}
	return TaxID{value: value}, nil
}

// checkDigit is the modulo 11 digit of both ids. From right to left the
// weights go from 2 to heaviest and start over. A character is worth its
// ASCII code less that of '0', which makes a letter 17 and up.
func checkDigit(s string, heaviest int) string {
	sum, weight := 0, 2
	for i := len(s) - 1; i >= 0; i-- {
		sum += int(s[i]-'0') * weight
		weight++
		if weight > heaviest {
			weight = 2
		}
	}
	rest := sum % 11
	if rest < 2 {
		return "0"
	}
	return string(rune('0' + 11 - rest))
}

func (id TaxID) Type() TaxIDType {
	if len(id.value) == cpfLen {
		return CPF
	}
	return CNPJ
}

// Reveal is the whole id, without punctuation. It's for sealing it.
func (id TaxID) Reveal() string { return id.value }

// Masked shows enough for who typed it to know which one it is.
func (id TaxID) Masked() string {
	v := id.value
	switch len(v) {
	case cpfLen:
		return "***.***.*" + v[7:9] + "-" + v[9:]
	case cnpjLen:
		return "**.***.***/" + v[8:12] + "-" + v[12:]
	}
	return ""
}

func (id TaxID) String() string { return id.Masked() }

// Format masks every verb, %#v included.
func (id TaxID) Format(f fmt.State, _ rune) { _, _ = f.Write([]byte(id.Masked())) }

func (id TaxID) LogValue() slog.Value { return slog.StringValue(id.Masked()) }

func (id TaxID) MarshalText() ([]byte, error) { return []byte(id.Masked()), nil }
