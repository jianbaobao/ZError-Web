package api

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"zerror-fnos/internal/browser"
)

// dispatchBrowser routes the browser_* command family to the headless Chrome
// manager. It returns ok=false when the command is not a browser command.
func dispatchBrowser(mgr *browser.Manager, cmd string, a map[string]any) (any, bool, error) {
	if !strings.HasPrefix(cmd, "browser_") {
		return nil, false, nil
	}
	if mgr == nil {
		return nil, true, fmt.Errorf("%w: 内嵌浏览器未启用", browser.ErrUnavailable)
	}
	id := str(a, "id")

	nilResult := func(err error) (any, bool, error) { return nil, true, err }

	switch cmd {
	case "browser_engine":
		// The frontend uses "cef" to pick CDP-flavoured code paths (screenshot
		// via DevTools, no DOM overlay assumptions). Chrome over CDP matches.
		return "cef", true, nil
	case "browser_protocol":
		return "cdp", true, nil
	case "browser_capabilities":
		// Field names must match BrowserCapabilities in the frontend
		// (services/browser/capabilities.ts), which reads camelCase keys.
		return map[string]any{
			"secureFill":         false,
			"secureFillInFrames": false,
			"audioMute":          false,
			"snapshotViaScript":  true,
			"pageScriptActions":  true,
			"cdpInput":           true,
		}, true, nil

	case "browser_open":
		url := str(a, "url")
		hidden := boolv(a, "hidden", false)
		return nilResult(mgr.Open(id, url, hidden))
	case "browser_close":
		return nilResult(mgr.Close(id))
	case "browser_hide", "browser_hide_all":
		// Headless pages have no on-screen surface; hiding is a no-op.
		return nilResult(nil)
	case "browser_show":
		return nilResult(nil)
	case "browser_set_bounds", "browser_set_app_above_page", "browser_set_audio_muted",
		"browser_control_set", "browser_clear_cookies_noop":
		return nilResult(nil)

	case "browser_navigate":
		return nilResult(mgr.Navigate(id, str(a, "url")))
	case "browser_reload":
		return nilResult(mgr.Reload(id))
	case "browser_go_back":
		return nilResult(mgr.History(id, true))
	case "browser_go_forward":
		return nilResult(mgr.History(id, false))

	case "browser_get_state":
		state, err := mgr.State(id)
		if err != nil {
			return nil, true, err
		}
		return state, true, nil
	case "browser_screenshot":
		shot, err := mgr.Screenshot(id)
		if err != nil {
			return nil, true, err
		}
		return shot, true, nil
	case "browser_dom_html":
		html, err := mgr.DOMHTML(id)
		if err != nil {
			return nil, true, err
		}
		return html, true, nil

	case "browser_eval", "browser_eval_main", "browser_eval_frames":
		value, err := mgr.Eval(id, str(a, "script"))
		if err != nil {
			payload, _ := json.Marshal(map[string]any{"__error": err.Error()})
			return string(payload), true, nil
		}
		encoded, err := json.Marshal(value)
		if err != nil {
			return nil, true, err
		}
		return string(encoded), true, nil

	case "browser_set_zoom":
		return nilResult(mgr.SetZoom(id, floatv(a, "zoom", 1)))
	case "browser_cookies":
		cookies, err := mgr.Cookies(id, str(a, "url"))
		if err != nil {
			return nil, true, err
		}
		return cookies, true, nil
	case "browser_set_cookies":
		return nilResult(mgr.SetCookies(id, cookieList(a["cookies"])))
	case "browser_clear_cookies":
		return nilResult(mgr.ClearCookies(id))

	case "browser_press", "browser_type_focused":
		key := str(a, "key")
		if key == "" {
			key = str(a, "text")
		}
		return nilResult(mgr.PressKey(id, key))
	case "browser_cdp_click_at":
		return nilResult(mgr.ClickAt(id, floatv(a, "x", 0), floatv(a, "y", 0)))
	case "browser_cdp_hover":
		return nilResult(mgr.Hover(id, floatv(a, "x", 0), floatv(a, "y", 0)))
	case "browser_cdp_scroll":
		return nilResult(mgr.Scroll(id, floatv(a, "deltaY", floatv(a, "delta_y", 600))))

	case "browser_cdp_click", "browser_cdp_click_text", "browser_cdp_click_box",
		"browser_cdp_click_node":
		selector := firstNonEmpty(str(a, "selector"), str(a, "text"), str(a, "label"))
		script := fmt.Sprintf(`(function(){
			var sel=%s, txt=%s;
			function visible(el){ if(!el) return false; var r=el.getBoundingClientRect();
				if(r.width<2||r.height<2) return false; var st=getComputedStyle(el);
				return st && st.visibility!=='hidden' && st.display!=='none'; }
			var el=null;
			if(sel){ try{ var list=document.querySelectorAll(sel);
				for(var i=0;i<list.length;i++){ if(visible(list[i])){ el=list[i]; break; } }
				if(!el && list.length) el=list[0]; }catch(e){} }
			if(!el && txt){ txt=txt.toLowerCase();
				var nodes=document.querySelectorAll('a,button,input,label,li,div,span');
				for(var j=0;j<nodes.length;j++){ var t=(nodes[j].innerText||nodes[j].value||'').trim().toLowerCase();
					if(t && t.indexOf(txt)>=0 && visible(nodes[j])){ el=nodes[j]; break; } } }
			if(!el) return {ok:false,error:'未找到目标元素'};
			try{ el.scrollIntoView({block:'center',inline:'nearest'}); }catch(e0){}
			try{ el.click(); }catch(e1){ return {ok:false,error:String(e1&&e1.message||e1)}; }
			return {ok:true,tag:el.tagName};
		})()`, jsString(selector), jsString(str(a, "text")))
		return evalJSON(mgr, id, script)

	case "browser_cdp_fill", "browser_cdp_fill_box":
		selector := firstNonEmpty(str(a, "selector"), str(a, "label"))
		text := firstNonEmpty(str(a, "text"), str(a, "value"))
		script := fmt.Sprintf(`(function(){
			var sel=%s, want=%s;
			function visible(el){ if(!el) return false; var r=el.getBoundingClientRect();
				if(r.width<2||r.height<2) return false; var st=getComputedStyle(el);
				return st && st.visibility!=='hidden' && st.display!=='none'; }
			var el=null;
			if(sel){ try{ var list=document.querySelectorAll(sel);
				for(var i=0;i<list.length;i++){ if(visible(list[i])){ el=list[i]; break; } }
				if(!el && list.length) el=list[0]; }catch(e){} }
			if(!el) return {ok:false,filled:false,error:'未找到输入框'};
			el.focus();
			var proto = el instanceof HTMLTextAreaElement ? HTMLTextAreaElement.prototype : HTMLInputElement.prototype;
			var setter = Object.getOwnPropertyDescriptor(proto,'value');
			if(setter && setter.set){ setter.set.call(el, want); } else { el.value = want; }
			el.dispatchEvent(new Event('input',{bubbles:true}));
			el.dispatchEvent(new Event('change',{bubbles:true}));
			return {ok:true,filled:true,length:want.length};
		})()`, jsString(selector), jsString(text))
		return evalJSON(mgr, id, script)

	case "browser_cdp_press":
		return nilResult(mgr.PressKey(id, str(a, "key")))
	case "browser_cdp_type_focused":
		text := str(a, "text")
		for _, ch := range text {
			if err := mgr.PressKey(id, string(ch)); err != nil {
				return nil, true, err
			}
		}
		return nil, true, nil

	case "browser_cdp_find", "browser_cdp_locate", "browser_cdp_find_wait":
		selector := str(a, "selector")
		script := fmt.Sprintf(`(function(){
			try{ var list=document.querySelectorAll(%s); var out=[];
				for(var i=0;i<list.length && out.length<20;i++){ var el=list[i];
					var r=el.getBoundingClientRect();
					out.push({x:Math.round(r.x+r.width/2),y:Math.round(r.y+r.height/2),
						w:Math.round(r.width),h:Math.round(r.height),tag:el.tagName,
						text:(el.innerText||'').slice(0,40)}); }
				return {ok:true,count:list.length,items:out};
			}catch(e){ return {ok:false,error:String(e&&e.message||e)}; }
		})()`, jsString(selector))
		return evalJSON(mgr, id, script)

	case "browser_cdp_snapshot":
		script := `(function(){
			var out=[]; var nodes=document.querySelectorAll('a,button,input,textarea,select,[role=button]');
			for(var i=0;i<nodes.length && out.length<120;i++){ var el=nodes[i];
				var r=el.getBoundingClientRect(); if(r.width<2||r.height<2) continue;
				out.push({tag:el.tagName, id:el.id||'', role:el.getAttribute('role')||'',
					text:(el.innerText||el.value||el.placeholder||'').trim().slice(0,50),
					x:Math.round(r.x+r.width/2), y:Math.round(r.y+r.height/2)}); }
			return out;
		})()`
		return evalJSON(mgr, id, script)

	case "browser_cdp_focus_node":
		selector := str(a, "selector")
		return evalJSON(mgr, id, fmt.Sprintf(
			`(function(){var el=document.querySelector(%s); if(!el) return {ok:false}; el.focus(); return {ok:true};})()`,
			jsString(selector)))

	case "browser_network_recent", "browser_network_watch":
		entries, err := mgr.RecentNetwork(id, int(i64(a, "limit", 100)))
		if err != nil {
			return nil, true, err
		}
		return map[string]any{"entries": entries, "count": len(entries)}, true, nil
	case "browser_cdp_stats":
		entries, err := mgr.RecentNetwork(id, 500)
		if err != nil {
			return nil, true, err
		}
		failed := 0
		var total int64
		for _, entry := range entries {
			if entry.Failed != "" || entry.Status >= 400 {
				failed++
			}
			total += entry.Duration
		}
		stats := map[string]any{"count": len(entries), "failed": failed}
		if len(entries) > 0 {
			stats["avgDurationMs"] = total / int64(len(entries))
		}
		return stats, true, nil
	case "browser_push_last":
		return nilResult(nil)
	}

	return nil, true, fmt.Errorf("%w: 未知浏览器命令 %s", browser.ErrBadRequest, cmd)
}

// evalJSON runs a script whose result is already JSON-friendly.
func evalJSON(mgr *browser.Manager, id, script string) (any, bool, error) {
	value, err := mgr.Eval(id, script)
	if err != nil {
		return nil, true, err
	}
	return value, true, nil
}

func floatv(a map[string]any, key string, def float64) float64 {
	if v, ok := a[key]; ok && v != nil {
		switch n := v.(type) {
		case float64:
			return n
		case int:
			return float64(n)
		case int64:
			return float64(n)
		case json.Number:
			if f, err := n.Float64(); err == nil {
				return f
			}
		}
	}
	return def
}

func jsString(value string) string {
	encoded, err := json.Marshal(value)
	if err != nil {
		return `""`
	}
	return string(encoded)
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return value
		}
	}
	return ""
}

func cookieList(raw any) []map[string]any {
	list, ok := raw.([]any)
	if !ok {
		return nil
	}
	out := make([]map[string]any, 0, len(list))
	for _, item := range list {
		if obj, ok := item.(map[string]any); ok {
			out = append(out, obj)
		}
	}
	return out
}

var _ = errors.Is