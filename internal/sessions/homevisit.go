package sessions

import (
	"github.com/onelotuspt/api/internal/db"
)

// HomeVisitView: TR-09/10 (kartu home visit, check-in GPS, checklist alat).
type HomeVisitView struct {
	View         View
	Visit        db.HomeVisit
	MedicalAlert *string
	CallVia      *string
}
