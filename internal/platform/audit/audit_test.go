package audit

import (
	"strings"
	"testing"

	"github.com/shopspring/decimal"
)

func TestNarrativeFormatters(t *testing.T) {
	bDesc := FormatBookingCreated("Budi", "Perawatan Luka", "Ns. Ratna")
	if !strings.Contains(bDesc, "Budi") || !strings.Contains(bDesc, "Perawatan Luka") || !strings.Contains(bDesc, "Ns. Ratna") {
		t.Fatalf("unexpected booking narrative: %s", bDesc)
	}

	pDesc := FormatPaymentSettled("Siti", decimal.NewFromInt(150000), "ORDER-123")
	if !strings.Contains(pDesc, "Siti") || !strings.Contains(pDesc, "ORDER-123") {
		t.Fatalf("unexpected payment narrative: %s", pDesc)
	}

	nDesc := FormatNakesVerified("Admin", "Ns. Ratna", "NURSE")
	if !strings.Contains(nDesc, "STR/SIP") || !strings.Contains(nDesc, "Ns. Ratna") {
		t.Fatalf("unexpected nakes verified narrative: %s", nDesc)
	}

	aDesc := FormatAmbulanceDispatched("Bambang", "AMB-01", "Jl. Sudirman No. 10")
	if !strings.Contains(aDesc, "AMB-01") || !strings.Contains(aDesc, "Jl. Sudirman No. 10") {
		t.Fatalf("unexpected ambulance narrative: %s", aDesc)
	}

	cDesc := FormatConsultationCompleted("dr. Andi", "Siti")
	if !strings.Contains(cDesc, "dr. Andi") || !strings.Contains(cDesc, "Siti") {
		t.Fatalf("unexpected consultation narrative: %s", cDesc)
	}
}
