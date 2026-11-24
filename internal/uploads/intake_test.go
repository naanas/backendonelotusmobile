package uploads

import "testing"

func TestJenisFileFormWeb(t *testing.T) {
	for _, m := range []string{"image/jpeg", "image/png", "image/webp", "image/heic", "application/pdf"} {
		if !intakeMimes[m] {
			t.Fatalf("%s seharusnya diterima", m)
		}
	}
	for _, m := range []string{"text/html", "image/svg+xml", "audio/mpeg", "video/mp4", "application/zip"} {
		if intakeMimes[m] {
			t.Fatalf("%s tidak boleh diterima dari form publik", m)
		}
	}
	html := []byte("<html><script>alert(1)</script></html>")
	if sniffOK("image/jpeg", html) {
		t.Fatal("HTML yang menyamar jadi JPG seharusnya ditolak")
	}
}
