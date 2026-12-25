package media

import (
	"net"
	"testing"
)

func approved() Contract {
	return Contract{ModelID: "image-v1", Endpoint: ImageEdit, Reviewed: true, ContractPassed: true,
		Fields:     map[string]Field{"size": {Values: []string{"512x512", "1024x1024"}, Required: true}, "count": {Integer: true, Min: 1, Max: 2}},
		Assets:     []AssetRule{{Field: "image", MinCount: 1, MaxCount: 2, MaxBytes: 1024, MaxTotalBytes: 1500, MIMETypes: []string{"image/png"}, AllowURL: true}},
		AssetHosts: []string{"assets.vendor.example.org"}, ResultHosts: []string{"results.vendor.example.org"}}
}

func TestDefaultDenyAndReviewedModel(t *testing.T) {
	r, err := NewRegistry(nil)
	if err != nil {
		t.Fatal(err)
	}
	req := Request{ModelID: "image-v1", Endpoint: ImageEdit, Parameters: map[string]any{"size": "512x512"}, Assets: []Asset{{Field: "image", MIME: "image/png", Size: 100}}}
	if r.Validate(req) == nil {
		t.Fatal("unknown model accepted")
	}
	c := approved()
	c.Reviewed = false
	if _, err = NewRegistry([]Contract{c}); err == nil {
		t.Fatal("unreviewed model accepted")
	}
	c = approved()
	r, err = NewRegistry([]Contract{c})
	if err != nil {
		t.Fatal(err)
	}
	if err = r.Validate(req); err != nil {
		t.Fatal(err)
	}
	bad := req
	bad.ModelID = "other"
	if r.Validate(bad) == nil {
		t.Fatal("other model accepted")
	}
	bad = req
	bad.Endpoint = VideoGeneration
	if r.Validate(bad) == nil {
		t.Fatal("other endpoint accepted")
	}
	bad = req
	bad.Parameters = map[string]any{"size": "512x512", "url": "https://evil.example"}
	if r.Validate(bad) == nil {
		t.Fatal("unknown field accepted")
	}
	bad = req
	bad.Parameters = map[string]any{"size": "2048x2048"}
	if r.Validate(bad) == nil {
		t.Fatal("enum bypass")
	}
	bad = req
	bad.Parameters = map[string]any{"size": "512x512", "count": float64(2)}
	if r.Validate(bad) == nil {
		t.Fatal("float bypass")
	}
	bad = req
	bad.Assets = nil
	if r.Validate(bad) == nil {
		t.Fatal("missing image")
	}
	bad = req
	bad.Assets = []Asset{{Field: "image", MIME: "image/png", Size: 1025}}
	if r.Validate(bad) == nil {
		t.Fatal("oversize")
	}
	bad = req
	bad.Assets = []Asset{{Field: "image", MIME: "image/png", Size: 800}, {Field: "image", MIME: "image/png", Size: 800}}
	if r.Validate(bad) == nil {
		t.Fatal("total oversized")
	}
	bad = req
	bad.Assets = []Asset{{Field: "image", MIME: "image/jpeg", Size: 100}}
	if r.Validate(bad) == nil {
		t.Fatal("mime bypass")
	}
	bad = req
	bad.Assets = []Asset{{Field: "image", MIME: "image/png", Size: 100, URL: "https://assets.vendor.example.org/obj"}}
	if r.Validate(bad) != nil {
		t.Fatal("approved asset URL rejected")
	}
	bad.Assets[0].URL = "file:///etc/passwd"
	if r.Validate(bad) == nil {
		t.Fatal("file URL")
	}
}

func TestURLAndRedirectDenials(t *testing.T) {
	hosts := []string{"results.vendor.example.org"}
	good := "https://results.vendor.example.org/object?id=1"
	if err := ValidateURL(good, hosts); err != nil {
		t.Fatal(err)
	}
	for _, raw := range []string{
		"http://127.0.0.1/a", "https://[::1]/a", "https://results.vendor.example.org@127.0.0.1/a",
		"https://evil.example.org/a", "https://results.vendor.example.org.evil.org/a",
		"https://results.vendor.example.org.:443/a", "https://results.vendor.example.org:443/a",
		"https://results.vendor.example.org\\@evil.org/a", "https://results.vendor.example.org/#fragment",
		"file:///etc/passwd", "http://169.254.169.254/latest/meta-data", "https://localhost/a",
	} {
		if ValidateURL(raw, hosts) == nil {
			t.Errorf("accepted %q", raw)
		}
	}
	if next, err := CheckRedirect(good, "/other", hosts); err != nil || next != "https://results.vendor.example.org/other" {
		t.Fatalf("relative redirect: %q %v", next, err)
	}
	for _, location := range []string{"http://results.vendor.example.org/other", "https://evil.org/", "//127.0.0.1/a", "file:///etc/passwd"} {
		if _, err := CheckRedirect(good, location, hosts); err == nil {
			t.Errorf("redirect accepted %q", location)
		}
	}
	r, err := NewRegistry([]Contract{approved()})
	if err != nil {
		t.Fatal(err)
	}
	if r.ValidateResultURL("image-v1", ImageEdit, good) != nil {
		t.Fatal("result denied")
	}
	if r.ValidateResultURL("other", ImageEdit, good) == nil {
		t.Fatal("unknown result model")
	}
}

func TestResolvedIP(t *testing.T) {
	for _, ip := range []string{"127.0.0.1", "10.0.0.1", "169.254.169.254", "100.64.0.1", "192.0.2.1", "::1", "fc00::1", "::ffff:127.0.0.1"} {
		if ValidateResolvedIP(net.ParseIP(ip)) == nil {
			t.Errorf("accepted special IP %s", ip)
		}
	}
	if ValidateResolvedIP(net.ParseIP("8.8.8.8")) != nil {
		t.Fatal("public IP denied")
	}
}

func TestInvalidContractsAndLimits(t *testing.T) {
	c := approved()
	for _, mutate := range []func(*Contract){
		func(c *Contract) { c.ContractPassed = false },
		func(c *Contract) { c.Fields["open_url"] = Field{Values: []string{}} },
		func(c *Contract) { c.AssetHosts = []string{"127.0.0.1"} },
		func(c *Contract) { c.ResultHosts = []string{"localhost"} },
		func(c *Contract) { c.Assets[0].MaxTotalBytes = 101 << 20 },
		func(c *Contract) { c.Assets[0].MaxCount = 17 },
		func(c *Contract) { c.Assets[0].MIMETypes = []string{"image/png;evil=true"} },
	} {
		c = approved()
		mutate(&c)
		if _, err := NewRegistry([]Contract{c}); err == nil {
			t.Fatalf("unsafe contract accepted: %+v", c)
		}
	}
	c = approved()
	if _, err := NewRegistry([]Contract{c, c}); err == nil {
		t.Fatal("duplicate registration accepted")
	}
	r, err := NewRegistry([]Contract{approved()})
	if err != nil {
		t.Fatal(err)
	}
	req := Request{ModelID: "image-v1", Endpoint: ImageEdit, Parameters: map[string]any{"size": "512x512"}, Assets: []Asset{
		{Field: "image", MIME: "image/png", Size: 10}, {Field: "image", MIME: "image/png", Size: 10}, {Field: "image", MIME: "image/png", Size: 10},
	}}
	if r.Validate(req) == nil {
		t.Fatal("excess image count accepted")
	}
	req.Assets = []Asset{{Field: "image", MIME: "image/png", Size: 10, URL: "https://assets.vendor.example.org.evil.org/a"}}
	if r.Validate(req) == nil {
		t.Fatal("asset origin bypass")
	}
}

func TestResultURLAcceptsNewHostWithoutChangingInputPolicy(t *testing.T) {
	r, err := NewRegistry([]Contract{approved()})
	if err != nil {
		t.Fatal(err)
	}
	if err := r.ValidateResultURL("image-v1", ImageEdit, "https://new-cdn.example.org/image.png"); err != nil {
		t.Fatal(err)
	}
	if err := r.ValidateResultURL("image-v1", ImageEdit, "http://new-cdn.example.org/image.png"); err != nil {
		t.Fatal(err)
	}
	if r.ValidateResultURL("image-v1", ImageEdit, "ftp://new-cdn.example.org/image.png") == nil {
		t.Fatal("unsupported scheme accepted")
	}
	if ValidateURL("https://new-cdn.example.org/image.png", []string{"assets.vendor.example.org"}) == nil {
		t.Fatal("input allowlist bypassed")
	}
}
