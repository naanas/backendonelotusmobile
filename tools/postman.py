#!/usr/bin/env python3
"""Buat Postman collection (v2.1) + environment lokal dari docs/openapi.yaml.

Pakai:  python3 tools/postman.py        (butuh PyYAML: pip install pyyaml)
Hasil:  docs/postman/OneLotus-API-v1.postman_collection.json
        docs/postman/OneLotus-Lokal.postman_environment.json
"""
import json, re, sys, uuid, pathlib, yaml

ROOT = pathlib.Path(__file__).resolve().parent.parent
spec = yaml.safe_load((ROOT / "docs/openapi.yaml").read_text())
comp = spec["components"]

# ---------- contoh body dari schema ----------

def resolve(s):
    seen = 0
    while isinstance(s, dict) and "$ref" in s and seen < 20:
        name = s["$ref"].split("/")[-1]
        s = comp["schemas"][name]
        seen += 1
    return s

STR_HINTS = {
    "phone": "081234567890", "username": "{{username}}", "password": "{{password}}", "device_id": "{{deviceId}}",
    "platform": "android", "refresh_token": "{{staffRefresh}}", "code": "123456", "otp_code": "123456",
    "name": "Contoh", "reason": "Uji Postman", "note": "Uji Postman", "email": "uji@example.com",
    "address": "Jl. Contoh No. 1, Malang", "branch_id": "{{branchId}}", "patient_id": "{{patientId}}",
    "session_id": "{{sessionId}}", "service_id": "{{serviceId}}", "therapist_id": "{{therapistId}}",
    "invoice_id": "{{invoiceId}}", "package_id": "{{packageId}}", "cashier_id": "{{cashierId}}",
    "exercise_id": "{{exerciseId}}", "template_id": "{{templateId}}", "room_id": "{{roomId}}",
    "program_item_id": "{{programItemId}}", "address_id": "{{addressId}}", "staff_id": "{{staffId}}",
    "voucher_code": None, "policy_version": "app", "period": "2026-10", "device_name": "Postman",
    "app_version": "{{appVersion}}", "title": "Uji Postman", "body": "Uji Postman", "label": "Rumah", "key": "uji_postman",
    "description": "Uji Postman", "new_password": "{{newPassword}}", "old_password": "{{password}}",
    "mime": "image/jpeg", "complaint": "Nyeri punggung bawah", "reason_code": "other",
    "push_token": "token-fcm-uji", "captcha_token": "uji", "text": "Uji Postman",
}
STR_HINTS["phone"] = "{{patientPhone}}"
# query yang dibiarkan aktif walau opsional (tanpa ini endpoint menolak)
ENABLED_QUERY = {"service_id"}

def example(s, key=None, depth=0):
    s = resolve(s)
    if not isinstance(s, dict) or depth > 6:
        return None
    if "example" in s:
        return s["example"]
    if key in STR_HINTS and s.get("type") in (None, "string") and "enum" not in s:
        return STR_HINTS[key]
    for k in ("allOf",):
        if k in s:
            out = {}
            for part in s[k]:
                v = example(part, key, depth + 1)
                if isinstance(v, dict):
                    out.update(v)
            return out
    for k in ("oneOf", "anyOf"):
        if k in s:
            return example(s[k][0], key, depth + 1)
    if "enum" in s:
        return s["enum"][0]
    if "default" in s:
        return s["default"]
    t = s.get("type")
    if isinstance(t, list):
        t = next((x for x in t if x != "null"), None)
    if t == "object" or "properties" in s:
        props = s.get("properties", {})
        req = set(s.get("required", []))
        out = {}
        for name, ps in props.items():
            rp = resolve(ps)
            if rp.get("readOnly"):
                continue
            # field opsional yang nullable dilewati agar body ringkas (isi sendiri bila perlu)
            if name not in req and (rp.get("nullable") or "null" in (rp.get("type") or [])):
                continue
            out[name] = example(ps, name, depth + 1)
        return out
    if t == "array":
        item = example(s.get("items", {}), key, depth + 1)
        return [] if item is None else [item]
    if t == "integer":
        return s.get("minimum", 1) if s.get("minimum", 0) > 0 else 1
    if t == "number":
        return 1.0
    if t == "boolean":
        return True
    if t == "string":
        f = s.get("format")
        return {"date": "2026-10-21", "date-time": "2026-10-21T03:00:00Z", "uuid": "00000000-0000-0000-0000-000000000000",
                "uri": "https://example.com", "email": "uji@example.com"}.get(f, "teks")
    return None

# ---------- variabel id per segmen path ----------

SINGULAR = {"patients": "patient", "sessions": "session", "invoices": "invoice", "payments": "payment", "receipts": "receipt",
            "refunds": "refund", "bookings": "booking", "branches": "branch", "services": "service", "packages": "package",
            "vouchers": "voucher", "templates": "template", "exercises": "exercise", "staff": "staff", "therapists": "therapist",
            "approvals": "approval", "announcements": "announcement", "notifications": "notification", "attachments": "attachment",
            "rooms": "room", "exports": "export", "reconciliation": "settlement", "commission-rules": "commissionRule",
            "cash-handovers": "handover", "leave-requests": "leave", "addresses": "address", "availability-blocks": "block",
            "intake-submissions": "intake", "intake": "intake", "exercise-programs": "program", "reschedule-requests": "reschedule",
            "blocks": "block", "submissions": "intake"}

def var_for(segments, i):
    prev = segments[i - 1] if i > 0 else "item"
    name = SINGULAR.get(prev, re.sub(r"[^a-zA-Z]", "", prev.rstrip("s")) or "item")
    return name + "Id"

PATIENT_PREFIX = ("/v1/patient/", "/v1/auth/patient/")

def auth_for(path, op):
    sec = op.get("security", spec.get("security"))
    if sec == []:
        return {"type": "noauth"}
    tok = "{{patientToken}}" if path.startswith(PATIENT_PREFIX) else "{{staffToken}}"
    return {"type": "bearer", "bearer": [{"key": "token", "value": tok, "type": "string"}]}

def params_of(op, path_item):
    out = []
    for p in path_item.get("parameters", []) + op.get("parameters", []):
        if "$ref" in p:
            p = comp["parameters"][p["$ref"].split("/")[-1]]
        out.append(p)
    return out

# ---------- skrip tes: simpan token & id otomatis ----------

def tests_for(method, path, segments):
    js = ["const j = pm.response.json ? (()=>{try{return pm.response.json()}catch(e){return {}}})() : {};",
          "const d = j.data || {};"]
    if path == "/v1/auth/staff/login" or path == "/v1/auth/staff/first-login":
        js += ["if (d.access_token) { pm.collectionVariables.set('staffToken', d.access_token); pm.collectionVariables.set('staffRefresh', d.refresh_token); }"]
    elif path == "/v1/auth/refresh":
        js += ["if (d.access_token) { pm.collectionVariables.set('staffToken', d.access_token); pm.collectionVariables.set('staffRefresh', d.refresh_token); }"]
    elif path in ("/v1/auth/patient/register", "/v1/auth/patient/login"):
        js += ["const t = d.tokens || {};",
               "if (t.access_token) { pm.collectionVariables.set('patientToken', t.access_token); pm.collectionVariables.set('patientRefresh', t.refresh_token); }"]
    elif method == "post" and path.endswith("/payments"):
        js += ["const p = d.payment || {}; if (p.id) pm.collectionVariables.set('paymentId', p.id);",
               "const r = d.receipt || {}; if (r.id) pm.collectionVariables.set('receiptId', r.id);"]
    elif method == "post" and "{" not in path and segments:
        var = SINGULAR.get(segments[-1])
        if var:
            js += [f"const obj = d.booking || d.invoice || d; if (obj && obj.id) pm.collectionVariables.set('{var}Id', obj.id);"]
    elif method == "get" and "{" not in path and segments and SINGULAR.get(segments[-1]):
        var = SINGULAR[segments[-1]] + "Id"
        js += ["const list = Array.isArray(j.data) ? j.data : (d.items || []);",
               f"if (list.length && list[0].id && !pm.collectionVariables.get('{var}')) pm.collectionVariables.set('{var}', list[0].id);"]
    elif method == "post" and path.endswith("/payments"):
        js += ["const p = d.payment || {}; if (p.id) pm.collectionVariables.set('paymentId', p.id);",
               "const r = d.receipt || {}; if (r.id) pm.collectionVariables.set('receiptId', r.id);"]
    js += ["pm.test('status 2xx', () => pm.expect(pm.response.code).to.be.within(200, 299));"]
    return [{"listen": "test", "script": {"type": "text/javascript", "exec": js}}]

# ---------- request ----------

def make_request(path, method, op, path_item):
    segments = [s for s in path.split("/") if s][1:]  # tanpa "v1"
    raw_segments, pvars = [], []
    for i, s in enumerate(segments):
        m = re.fullmatch(r"\{(.+)\}", s)
        if m:
            v = var_for(segments, i)
            raw_segments.append(":" + m.group(1))
            pvars.append({"key": m.group(1), "value": "{{" + v + "}}"})
        else:
            raw_segments.append(s)
    headers = [{"key": "X-App-Version", "value": "{{appVersion}}"}, {"key": "X-Device-Id", "value": "{{deviceId}}"}]
    query = []
    for p in params_of(op, path_item):
        loc, name = p.get("in"), p.get("name")
        if loc == "header":
            if name == "Idempotency-Key":
                headers.append({"key": name, "value": "{{$guid}}"})
            elif name == "X-Branch-Id":
                headers.append({"key": name, "value": "{{branchId}}", "disabled": not p.get("required")})
            elif name == "If-Match":
                headers.append({"key": name, "value": "{{etag}}", "disabled": not p.get("required")})
            else:
                headers.append({"key": name, "value": "", "disabled": not p.get("required")})
        elif loc == "query":
            val = example(p.get("schema", {}), name)
            if name.endswith("_id") and isinstance(STR_HINTS.get(name), str):
                val = STR_HINTS[name]
            query.append({"key": name, "value": "" if val is None else str(val).lower() if isinstance(val, bool) else str(val),
                          "disabled": not (p.get("required") or name in ENABLED_QUERY), "description": p.get("description", "")})
    body = None
    rb = op.get("requestBody")
    if rb:
        content = rb.get("content", {})
        if "application/json" in content:
            ex = content["application/json"].get("example") or example(content["application/json"].get("schema", {}))
            if path.startswith("/v1/auth/patient") and isinstance(ex, dict) and "password" in ex:
                ex["password"] = "{{patientPassword}}"
            headers.append({"key": "Content-Type", "value": "application/json"})
            body = {"mode": "raw", "raw": json.dumps(ex, indent=2, ensure_ascii=False), "options": {"raw": {"language": "json"}}}
        elif "multipart/form-data" in content:
            body = {"mode": "formdata", "formdata": [{"key": "file", "type": "file", "src": ""}]}
        else:
            ct = next(iter(content), None)
            if ct:
                headers.append({"key": "Content-Type", "value": ct})
                body = {"mode": "raw", "raw": ""}
    desc = "\n\n".join(x for x in (op.get("summary"), op.get("description")) if x)
    req = {
        "method": method.upper(),
        "header": headers,
        "auth": auth_for(path, op),
        "url": {"raw": "{{baseUrl}}/v1/" + "/".join(raw_segments) + ("?" + "&".join(f"{q['key']}={q['value']}" for q in query if not q["disabled"]) if any(not q["disabled"] for q in query) else ""),
                "host": ["{{baseUrl}}"], "path": ["v1"] + raw_segments, "query": query, "variable": pvars},
        "description": desc,
    }
    if body:
        req["body"] = body
    name = op.get("summary") or f"{method.upper()} {path}"
    return {"name": f"{method.upper()} {path} — {name}" if op.get("summary") else name, "request": req,
            "event": tests_for(method, path, segments)}

ORDER = ["post", "get", "put", "patch", "delete"]
folders = {t["name"]: {"name": t["name"], "description": t.get("description", ""), "item": []} for t in spec.get("tags", [])}
count = 0
for path, item in spec["paths"].items():
    for method in sorted((m for m in item if m in ORDER), key=ORDER.index):
        op = item[method]
        tag = (op.get("tags") or ["Lainnya"])[0]
        folders.setdefault(tag, {"name": tag, "item": []})["item"].append(make_request(path, method, op, item))
        count += 1

# ---------- rute di luar spec (route chi biasa) ----------

def extra(name, method, path, desc, token="{{staffToken}}", body=None, tests=None):
    segs = [s for s in path.split("/") if s][1:]
    r = {"method": method, "header": [{"key": "X-App-Version", "value": "{{appVersion}}"}, {"key": "X-Device-Id", "value": "{{deviceId}}"}],
         "auth": {"type": "bearer", "bearer": [{"key": "token", "value": token, "type": "string"}]},
         "url": {"raw": "{{baseUrl}}" + path, "host": ["{{baseUrl}}"], "path": [s for s in path.split("/") if s]}, "description": desc}
    if body is not None:
        r["header"].append({"key": "Content-Type", "value": "application/json"})
        r["body"] = {"mode": "raw", "raw": json.dumps(body, indent=2), "options": {"raw": {"language": "json"}}}
    out = {"name": name, "request": r}
    if tests:
        out["event"] = [{"listen": "test", "script": {"type": "text/javascript", "exec": tests}}]
    return out

extras = {"name": "Tambahan (di luar spec)", "description": "Rute chi biasa yang tidak ada di openapi.yaml — lihat docs/rewrite-progress.md.", "item": [
    extra("GET tagihan untuk sesi", "GET", "/v1/sessions/{{sessionId}}/invoice", "Tagihan (draft dibuat bila belum ada) untuk sesi selesai."),
    extra("GET foto bukti transfer", "GET", "/v1/payments/{{paymentId}}/proof", "Alamat API isi bukti transfer (payments.verify_transfer); buka dengan GET isi lampiran."),
    extra("PUT isi lampiran", "PUT", "/v1/uploads/{{attachmentId}}/content", "Isi file mentah (Body → binary, pilih file; ukuran = size_bytes tiket). Server mengenkripsi AES-256-GCM sebelum menyimpan."),
    extra("GET isi lampiran", "GET", "/v1/attachments/{{attachmentId}}/content", "Isi file asli (didekripsi server, dicatat di audit log). Rontgen butuh attachments.xray.read."),
    extra("GET realtime (SSE)", "GET", "/v1/events", "Server-Sent Events: perubahan antrian/sesi/pembayaran. Postman menampilkan stream."),
    extra("POST refresh token pasien", "POST", "/v1/auth/refresh", "Refresh untuk token pasien.", token="",
          body={"refresh_token": "{{patientRefresh}}", "device_id": "{{deviceId}}"},
          tests=["const d=(pm.response.json()||{}).data||{}; if(d.access_token){pm.collectionVariables.set('patientToken',d.access_token);pm.collectionVariables.set('patientRefresh',d.refresh_token);}"]),
]}

VARS = ["baseUrl", "appVersion", "deviceId", "username", "password", "newPassword", "patientPhone", "patientPassword", "staffToken", "staffRefresh", "patientToken",
        "patientRefresh", "branchId", "etag"]
id_vars = sorted({v["value"].strip("{}") for f in folders.values() for it in f["item"] for v in it["request"]["url"].get("variable", [])}
                 | {v for v in STR_HINTS.values() if isinstance(v, str) and v.startswith("{{") and v.endswith("Id}}") for v in [v.strip("{}")]}
                 | {"receiptId", "paymentId"})
defaults = {"baseUrl": "http://localhost:58090", "appVersion": "1.0.0", "deviceId": "postman-1", "username": "demo.kasir", "password": "Sip123456"}

collection = {
    "info": {"_postman_id": str(uuid.uuid5(uuid.NAMESPACE_URL, "onelotus-api-v1")), "name": "One Lotus API v1",
             "description": (
                 "Dibuat otomatis dari docs/openapi.yaml oleh tools/postman.py.\n\n"
                 "Mulai: 'Sistem & autentikasi' → POST /v1/auth/staff/login (username/password dari variabel) — token staf tersimpan otomatis.\n"
                 "Pasien: POST /v1/auth/patient/login (patientPhone + patientPassword). Belum punya akun: POST /v1/auth/patient/otp (purpose=register) lalu /v1/auth/patient/register (kode OTP dari WA + password) — token pasien tersimpan otomatis.\n"
                 "Request POST pembuat data menyimpan id ke variabel (patientId, invoiceId, …). Idempotency-Key diisi {{$guid}} otomatis."),
             "schema": "https://schema.getpostman.com/json/collection/v2.1.0/collection.json"},
    "item": [f for f in folders.values() if f["item"]] + [extras],
    "variable": [{"key": k, "value": defaults.get(k, "")} for k in VARS] + [{"key": k, "value": ""} for k in id_vars if k not in VARS],
}
env = {"id": str(uuid.uuid5(uuid.NAMESPACE_URL, "onelotus-env-lokal")), "name": "One Lotus — Lokal",
       "values": [{"key": "baseUrl", "value": "http://localhost:58090", "enabled": True},
                  {"key": "username", "value": "demo.kasir", "enabled": True},
                  {"key": "password", "value": "Sip123456", "type": "secret", "enabled": True}],
       "_postman_variable_scope": "environment"}

out = ROOT / "docs/postman"
out.mkdir(parents=True, exist_ok=True)
(out / "OneLotus-API-v1.postman_collection.json").write_text(json.dumps(collection, indent=2, ensure_ascii=False))
(out / "OneLotus-Lokal.postman_environment.json").write_text(json.dumps(env, indent=2, ensure_ascii=False))
print(f"{count} endpoint spec + {len(extras['item'])} tambahan → {out}")
