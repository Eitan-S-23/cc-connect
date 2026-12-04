package relaypeer

import "testing"

func TestCloudStudioURLAppAccessDomainWithoutLegacyRegion(t *testing.T) {
	env := map[string]string{"X_IDE_SPACE_KEY": "workspace123", "IDE_APP_ACCESS_URL_DOMAIN": "app.cloudstudio.work"}
	getenv := func(key string) string { return env[key] }
	got, err := CloudStudioURL(getenv, 9000)
	if err != nil || got != "https://workspace123--9000.app.cloudstudio.work" {
		t.Fatalf("current Cloud Studio environment: got %q, %v", got, err)
	}
	for _, domain := range []string{"", "https://app.cloudstudio.work", "user@app.cloudstudio.work", "app.cloudstudio.work?token=secret", "app.cloudstudio.work/path", "app.cloudstudio.work:443", "app..cloudstudio.work"} {
		env["IDE_APP_ACCESS_URL_DOMAIN"] = domain
		if _, err := CloudStudioURL(getenv, 9000); err == nil {
			t.Fatalf("accepted invalid domain %q", domain)
		}
	}
}
