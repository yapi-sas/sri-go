package identificacion

import "testing"

func TestValidarCedula(t *testing.T) {
	for _, ok := range []string{"1711111110", "0900000001", "1700000001"} {
		if err := ValidarCedula(ok); err != nil {
			t.Errorf("ValidarCedula(%s) = %v, want ok", ok, err)
		}
	}
	for _, bad := range []string{"1711111111", "171111111", "2511111110", "1771111110", "171111111X"} {
		if err := ValidarCedula(bad); err == nil {
			t.Errorf("ValidarCedula(%s) accepted it", bad)
		}
	}
}

func TestValidarRUC(t *testing.T) {
	for _, ok := range []string{"1790000001001", "1791111117001", "1711111110001"} {
		if err := ValidarRUC(ok); err != nil {
			t.Errorf("ValidarRUC(%s) = %v, want ok", ok, err)
		}
	}
	for _, bad := range []string{"1790000002001", "1790000001000", "1711111110000", "1781111110001", "179000000100"} {
		if err := ValidarRUC(bad); err == nil {
			t.Errorf("ValidarRUC(%s) accepted it", bad)
		}
	}
}
