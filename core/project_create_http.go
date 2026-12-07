package core

import (
	"crypto/hmac"
	"crypto/rand"
	"encoding/json"
	"html/template"
	"net/http"
	"strings"
	"time"
)

func (p *ProjectCreator) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("X-Frame-Options", "DENY")
	if r.Method == http.MethodGet {
		nonce := rand.Text()
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Content-Security-Policy", "default-src 'none'; script-src 'nonce-"+nonce+"'; style-src 'nonce-"+nonce+"'; connect-src 'self'; base-uri 'none'; frame-ancestors 'none'; form-action 'none'")
		_ = projectCreationPage.Execute(w, struct{ Nonce string }{nonce})
		return
	}
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 2048)
	var request struct{ ID, Token string }
	if json.NewDecoder(r.Body).Decode(&request) != nil || !validProviderSyncID(request.ID) {
		http.Error(w, "invalid batch", http.StatusBadRequest)
		return
	}
	journal, err := p.journal()
	batch, ok := journal.Batches[request.ID]
	if err != nil || !ok || !hmac.Equal([]byte(request.Token), []byte(p.token(batch))) || time.Now().After(batch.Expires) || batch.State == "cancelled" || !p.rm.instanceAuthority(batch.Owner) {
		http.Error(w, "batch unavailable or expired", http.StatusForbidden)
		return
	}
	p.rm.mu.RLock()
	engine := p.rm.engines[batch.Owner.Project]
	p.rm.mu.RUnlock()
	if engine == nil {
		http.Error(w, "project unavailable", http.StatusForbidden)
		return
	}
	type row struct{ Name, Bot, State string }
	var rows []row
	link := ""
	for _, item := range batch.Items {
		state := item.State
		if state == "saved" && p.runtimeReady(item.Spec.Name, item.Platform) {
			state = "ready"
		}
		rows = append(rows, row{Name: item.Spec.Name, Bot: item.Spec.BotName, State: engine.i18n.T(MsgKey("project_create_" + state))})
		if item.State == "waiting" && batch.State == "active" {
			var registration ProjectRegistration
			if p.unseal(batch.ID, item.Secrets, &registration) == nil && time.Now().Before(registration.Expires) && validProjectAuthorizationURL(registration.URL) {
				link = registration.URL
			}
		}
	}
	labels := map[string]string{}
	for _, key := range []string{"title", "authorize", "page_help", "page_auto", "complete", "local_link"} {
		labels[key] = engine.i18n.T(MsgKey("project_create_" + key))
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(struct {
		Rows   []row
		URL    string
		Done   bool
		Labels map[string]string
	}{rows, link, batch.State == "complete", labels})
}

var projectCreationPage = template.Must(template.New("project-creation").Parse(strings.TrimSpace(`
<!doctype html><html lang="en"><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1">
<title>CC Connect | Project setup</title>
<style nonce="{{.Nonce}}">
:root{color-scheme:light;--ink:#173d34;--paper:#f8f6ed;--line:#d5ddd5}*{box-sizing:border-box}body{margin:0;color:var(--ink);background:linear-gradient(135deg,#eef4eb,var(--paper));font:17px Georgia,serif;min-height:100vh}main{max-width:760px;margin:auto;padding:48px 24px}h1{font-weight:500;font-size:clamp(30px,6vw,48px);margin:15px 0}small{letter-spacing:.18em}p{line-height:1.7}button{background:var(--ink);color:white;border:0;border-radius:4px;padding:14px 20px;font:inherit;cursor:pointer}button:disabled{opacity:.45;cursor:wait}label{display:block;margin:20px 0}ol{padding:0;list-style:none}li{border-top:1px solid var(--line);padding:18px 0;display:grid;gap:6px}span{font-size:15px}#status{min-height:28px}footer{margin-top:35px;font-size:14px}
</style><main><small>CC CONNECT / SETUP</small><h1 id="title">Project setup / 创建项目</h1>
<p id="help">Keep this page open while authorizing each robot.</p><p id="status" role="status">Loading...</p>
<button id="authorize" disabled>Authorize / 授权创建</button><label><input id="auto" type="checkbox"> <span id="autoLabel">Continue in the authorization window / 连续打开下一项</span></label>
<ol id="items"></ol><footer>CC Connect</footer></main>
<script nonce="{{.Nonce}}">
const parts=location.hash.slice(1).split('.');const credentials={ID:parts[0],Token:parts[1]};
let next='',last='',popup=null,done=false;const element=id=>document.getElementById(id);
element('authorize').onclick=()=>{if(!next)return;popup=window.open(next,'cc-project-authorize');last=next;};
async function refresh(){try{
const response=await fetch(location.pathname+location.search,{method:'POST',headers:{'Content-Type':'application/json'},body:JSON.stringify(credentials),cache:'no-store'});
if(!response.ok)throw Error('Batch unavailable or expired / 批次不可用或已过期');
const data=await response.json();next=data.URL;done=data.Done;
element('title').textContent=data.Labels.title;element('help').textContent=data.Labels.page_help;element('authorize').textContent=data.Labels.authorize;element('autoLabel').textContent=data.Labels.page_auto;element('authorize').disabled=!next;element('status').textContent=done?data.Labels.complete:'';
element('items').replaceChildren(...data.Rows.map(row=>{const li=document.createElement('li');const name=document.createElement('strong');name.textContent=row.Name+' / '+row.Bot;const state=document.createElement('span');state.textContent=row.State;li.append(name,state);return li;}));
if(next&&next!==last&&element('auto').checked&&popup&&!popup.closed){try{popup.location=next;last=next;}catch{popup=null;}}
}catch(error){element('status').textContent=error.message;element('authorize').disabled=true;}
if(!done)setTimeout(refresh,3000);}
refresh();
</script></html>
`)))
