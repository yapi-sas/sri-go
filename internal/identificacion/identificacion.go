// Package identificacion checks the check digit of Ecuadorian cédulas and
// RUCs. The tests use it to prove their invented data is well formed.
package identificacion

import (
	"errors"
	"fmt"
)

// ValidarCedula checks a 10-digit cédula: province 01–24 (or 30 for
// Ecuadorians abroad), third digit below 6, and the modulo-10 check digit.
func ValidarCedula(c string) error {
	if len(c) != 10 || !digits(c) {
		return errors.New("cédula: must be 10 digits")
	}
	if err := provincia(c); err != nil {
		return err
	}
	if c[2] >= '6' {
		return errors.New("cédula: third digit must be below 6")
	}
	sum := 0
	for i := 0; i < 9; i++ {
		v := int(c[i]-'0') * (2 - i%2)
		if v > 9 {
			v -= 9
		}
		sum += v
	}
	if want := (10 - sum%10) % 10; int(c[9]-'0') != want {
		return fmt.Errorf("cédula: check digit must be %d", want)
	}
	return nil
}

// ValidarRUC checks a 13-digit RUC of a natural person (a cédula plus an
// establishment number), a private company (third digit 9) or a public
// entity (third digit 6).
func ValidarRUC(r string) error {
	if len(r) != 13 || !digits(r) {
		return errors.New("RUC: must be 13 digits")
	}
	if err := provincia(r); err != nil {
		return err
	}
	switch {
	case r[2] < '6':
		if r[10:] == "000" {
			return errors.New("RUC: establishment number must not be 000")
		}
		return ValidarCedula(r[:10])
	case r[2] == '9':
		if r[10:] == "000" {
			return errors.New("RUC: establishment number must not be 000")
		}
		return mod11(r, []int{4, 3, 2, 7, 6, 5, 4, 3, 2}, 9)
	case r[2] == '6':
		if r[9:] == "0000" {
			return errors.New("RUC: establishment number must not be 0000")
		}
		return mod11(r, []int{3, 2, 7, 6, 5, 4, 3, 2}, 8)
	default:
		return errors.New("RUC: third digit must be below 6, 6 or 9")
	}
}

func mod11(r string, coefs []int, checkPos int) error {
	sum := 0
	for i, k := range coefs {
		sum += int(r[i]-'0') * k
	}
	want := 0
	if rem := sum % 11; rem != 0 {
		want = 11 - rem
	}
	if want == 10 || int(r[checkPos]-'0') != want {
		return errors.New("RUC: wrong check digit")
	}
	return nil
}

func provincia(s string) error {
	p := int(s[0]-'0')*10 + int(s[1]-'0')
	if (p < 1 || p > 24) && p != 30 {
		return fmt.Errorf("province code %02d does not exist", p)
	}
	return nil
}

func digits(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}
