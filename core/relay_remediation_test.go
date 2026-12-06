package core

import "testing"

func TestRelayRepeatedFormOpenAndResumePreserveIdentity(t *testing.T) {
	f := newLiveFixture(t)
	if err := f.rm.ensurePeers(); err != nil {
		t.Fatal(err)
	}
	p := &peerSetupPlatform{stubCardPlatform: stubCardPlatform{stubPlatformEngine: stubPlatformEngine{n: "test"}}}
	msg := &Message{Platform: "test", SessionKey: "test:b-chat:admin", UserID: "admin", ReplyCtx: liveTestContext{key: "test:b-chat:admin", private: true}}
	formID := func() string {
		for _, el := range p.lastCard(t).Elements {
			if form, ok := el.(CardForm); ok {
				return form.ID
			}
		}
		t.Fatal("missing form")
		return ""
	}
	f.b.openPeerForm(p, msg, "listen_proxy", nil, "")
	id := formID()
	f.b.openPeerForm(p, msg, "listen_proxy", nil, "")
	if formID() != id || len(f.rm.peerForms) != 1 {
		t.Fatal("opening a form duplicated its draft")
	}
	f.b.openPeerForm(p, msg, "listen_proxy", nil, "", id)
	if formID() != id || len(f.rm.peerForms) != 1 {
		t.Fatal("resume replaced the callback identity")
	}
}
