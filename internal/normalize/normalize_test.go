package normalize

import "testing"

func TestCanonicalURL(t *testing.T) {
	cases := [][2]string{
		{
			"https://nl.linkedin.com/jobs/view/senior-full-stack-developer-at-acme-4012345678?trk=public_jobs&refId=abc",
			"https://www.linkedin.com/jobs/view/4012345678/",
		},
		{
			"https://www.linkedin.com/jobs/search?currentJobId=4012345678&keywords=x",
			"https://www.linkedin.com/jobs/view/4012345678/",
		},
		{
			"https://nl.indeed.com/rc/clk?jk=abc123&from=serp&vjs=3",
			"https://nl.indeed.com/viewjob?jk=abc123",
		},
		{
			"https://boards.greenhouse.io/acme/jobs/123?gh_src=foo&utm_source=x#apply",
			"https://boards.greenhouse.io/acme/jobs/123",
		},
	}
	for _, tc := range cases {
		if got := CanonicalURL(tc[0]); got != tc[1] {
			t.Errorf("CanonicalURL(%q) = %q, want %q", tc[0], got, tc[1])
		}
	}
}

func TestNormalization(t *testing.T) {
	if got := NormCompany("Acme B.V."); got != "acme" {
		t.Errorf("NormCompany(Acme B.V.) = %q", got)
	}
	if got := NormCompany("Booking.com"); got != "booking" {
		t.Errorf("NormCompany(Booking.com) = %q", got)
	}
	if got := NormCompany("Ünïcorn GmbH (Amsterdam)"); got != "unicorn" {
		t.Errorf("NormCompany(Ünïcorn) = %q", got)
	}
	if got := NormTitle("Sr. Full-Stack Engineer (m/f/d) - Remote"); got != "senior fullstack engineer" {
		t.Errorf("NormTitle(Sr) = %q", got)
	}
	if got := NormTitle("Senior Fullstack Developer (m/v/x)"); got != "senior fullstack developer" {
		t.Errorf("NormTitle(mvx) = %q", got)
	}
	if got := NormLocation("Amsterdam, North Holland, Netherlands"); got != "amsterdam" {
		t.Errorf("NormLocation(Amsterdam) = %q", got)
	}
	if got := NormLocation("Remote - Netherlands"); got != "remote" {
		t.Errorf("NormLocation(Remote) = %q", got)
	}
	if got := NormLocation("Den Haag"); got != "the hague" {
		t.Errorf("NormLocation(Den Haag) = %q", got)
	}
}

func TestHTMLToText(t *testing.T) {
	got := HTMLToText("&lt;p&gt;Hi &amp;amp; bye&lt;/p&gt;&lt;ul&gt;&lt;li&gt;TS&lt;/li&gt;&lt;/ul&gt;")
	want := "Hi & bye\n\n• TS"
	if got != want {
		t.Errorf("HTMLToText = %q, want %q", got, want)
	}
}
