#!/usr/bin/env python3
"""Buat Postman collection (v2.1) + environment (Lokal & Production Render) dari docs/openapi.yaml.

Pakai:  python3 tools/postman.py
Hasil:  docs/postman/OneLotus-API-v1.postman_collection.json
        docs/postman/OneLotus-Lokal.postman_environment.json
        docs/postman/OneLotus-Render.postman_environment.json
"""
import json, re, uuid, pathlib, yaml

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
    "phone": "{{patientPhone}}", "username": "{{username}}", "password": "{{password}}", "device_id": "{{deviceId}}",
    "platform": "android", "refresh_token": "{{staffRefresh}}", "code": "123456", "otp_code": "123456",
    "verification_token": "{{verificationToken}}",
    "name": "Pasien Uji", "reason": "Uji Postman", "note": "Keluhan: Nyeri punggung bawah · sejak 2 minggu", "email": "uji@example.com",
    "address": "Jl. Ijen Besar No. 12, Malang", "branch_id": "{{branchId}}", "patient_id": "{{patientId}}",
    "session_id": "{{sessionId}}", "service_id": "{{serviceId}}", "therapist_id": "{{therapistId}}",
    "invoice_id": "{{invoiceId}}", "package_id": "{{packageId}}", "cashier_id": "{{cashierId}}",
    "exercise_id": "{{exerciseId}}", "template_id": "{{templateId}}", "room_id": "{{roomId}}",
    "program_item_id": "{{programItemId}}", "address_id": "{{addressId}}", "staff_id": "{{staffId}}",
    "voucher_code": None, "policy_version": "app", "period": "2026-11", "device_name": "Postman",
    "app_version": "{{appVersion}}", "title": "Uji Postman", "body": "Uji Postman", "label": "Rumah", "key": "uji_postman",
    "description": "Uji Postman", "new_password": "{{newPassword}}", "old_password": "{{password}}",
    "mime": "image/jpeg", "complaint": "Nyeri punggung bawah", "reason_code": "other",
    "push_token": "token-fcm-uji", "captcha_token": "uji", "text": "Uji Postman",
}
# query yang dibiarkan aktif walau opsional (tanpa ini endpoint menolak)
ENABLED_QUERY = {"service_id"}

def example(s, key=None, depth=0):
    s = resolve(s)
    if not isinstance(s, dict) or depth > 6:
        return None
    if key in STR_HINTS and s.get("type") in (None, "string") and "enum" not in s:
        return STR_HINTS[key]
    if "example" in s:
        return s["example"]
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
        return {"date": "2026-11-12", "date-time": "2026-11-12T03:00:00Z", "uuid": "00000000-0000-0000-0000-000000000000",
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

def set_var_js(key, expr):
    return f"pm.collectionVariables.set('{key}', {expr}); if (pm.environment.name) pm.environment.set('{key}', {expr});"

def tests_for(method, path, segments):
    js = ["const j = pm.response.json ? (()=>{try{return pm.response.json()}catch(e){return {}}})() : {};",
          "const d = j.data || {};"]
    if path in ("/v1/auth/staff/login", "/v1/auth/staff/first-login", "/v1/auth/refresh"):
        js += [f"if (d.access_token) {{ {set_var_js('staffToken', 'd.access_token')} {set_var_js('staffRefresh', 'd.refresh_token')} }}"]
    elif path == "/v1/auth/patient/otp/verify":
        js += [f"if (d.verification_token) {{ {set_var_js('verificationToken', 'd.verification_token')} }}"]
    elif path in ("/v1/auth/patient/register", "/v1/auth/patient/login"):
        js += ["const t = d.tokens || {};",
               f"if (t.access_token) {{ {set_var_js('patientToken', 't.access_token')} {set_var_js('patientRefresh', 't.refresh_token')} }}"]
    elif path == "/v1/patient/bookings" and method == "post":
        js += [f"if (d.booking && d.booking.id) {{ {set_var_js('bookingId', 'd.booking.id')} }}",
               f"if (d.booking && d.booking.session_id) {{ {set_var_js('sessionId', 'd.booking.session_id')} }}",
               f"if (d.dp_invoice && d.dp_invoice.id) {{ {set_var_js('invoiceId', 'd.dp_invoice.id')} }}"]
    elif path == "/v1/patient/invoices/{id}/pay" and method == "post":
        js += [f"if (d.payment && d.payment.id) {{ {set_var_js('paymentId', 'd.payment.id')} }}",
               f"if (d.payment && d.payment.gateway_ref) {{ {set_var_js('dupayTransactionId', 'd.payment.gateway_ref')} }}",
               f"if (d.invoice && d.invoice.id) {{ {set_var_js('invoiceId', 'd.invoice.id')} }}"]
    elif path == "/v1/patient/catalog" and method == "get":
        js += [f"if (Array.isArray(d.services) && d.services.length) {{ {set_var_js('serviceId', 'd.services[0].id')} }}",
               f"if (Array.isArray(d.packages) && d.packages.length) {{ {set_var_js('packageId', 'd.packages[0].id')} }}"]
    elif path == "/v1/patient/home" and method == "get":
        js += [f"if (Array.isArray(d.branches) && d.branches.length) {{ {set_var_js('branchId', 'd.branches[0].id')} }}"]
    elif method == "post" and path.endswith("/payments"):
        js += [f"const p = d.payment || {{}}; if (p.id) {{ {set_var_js('paymentId', 'p.id')} }}",
               f"const r = d.receipt || {{}}; if (r.id) {{ {set_var_js('receiptId', 'r.id')} }}"]
    elif method == "post" and "{" not in path and segments:
        var = SINGULAR.get(segments[-1])
        if var:
            js += [f"const obj = d.booking || d.invoice || d; if (obj && obj.id) {{ {set_var_js(var + 'Id', 'obj.id')} }}"]
    elif method == "get" and "{" not in path and segments and SINGULAR.get(segments[-1]):
        var = SINGULAR[segments[-1]] + "Id"
        js += ["const list = Array.isArray(j.data) ? j.data : (d.items || []);",
               f"if (list.length && list[0].id) {{ {set_var_js(var, 'list[0].id')} }}"]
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
            if path.startswith("/v1/auth/patient") and isinstance(ex, dict):
                if "password" in ex:
                    ex["password"] = "{{patientPassword}}"
                if "verification_token" in ex:
                    ex["verification_token"] = "{{verificationToken}}"
            if path == "/v1/patient/bookings" and isinstance(ex, dict):
                ex = {
                    "branch_id": "{{branchId}}",
                    "service_id": "{{serviceId}}",
                    "location_type": "clinic",
                    "start": "2026-11-12T02:00:00Z",
                    "note": "Keluhan: Nyeri punggung bawah · sejak 2 minggu · penyebab: kerja / posisi duduk",
                }
            if path == "/v1/patient/invoices/{id}/pay" and isinstance(ex, dict):
                ex = {
                    "method": "qris"
                }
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

# ---------- rute di luar spec (route chi biasa & Dupay Webhook) ----------

def extra(name, method, path, desc, token="{{staffToken}}", body=None, tests=None, prereq=None, extra_headers=None):
    headers = [{"key": "X-App-Version", "value": "{{appVersion}}"}, {"key": "X-Device-Id", "value": "{{deviceId}}"}]
    if extra_headers:
        headers.extend(extra_headers)
    auth = {"type": "noauth"} if not token else {"type": "bearer", "bearer": [{"key": "token", "value": token, "type": "string"}]}
    r = {"method": method, "header": headers, "auth": auth,
         "url": {"raw": "{{baseUrl}}" + path, "host": ["{{baseUrl}}"], "path": [s for s in path.split("/") if s]}, "description": desc}
    if body is not None:
        r["header"].append({"key": "Content-Type", "value": "application/json"})
        r["body"] = {"mode": "raw", "raw": json.dumps(body, indent=2), "options": {"raw": {"language": "json"}}}
    out = {"name": name, "request": r, "event": []}
    if prereq:
        out["event"].append({"listen": "prerequest", "script": {"type": "text/javascript", "exec": prereq}})
    if tests:
        out["event"].append({"listen": "test", "script": {"type": "text/javascript", "exec": tests}})
    return out

extras = {"name": "Tambahan & Dupay Webhook", "description": "Rute chi tambahan & simulasi callback webhook Dupay Orchestrator.", "item": [
    extra("POST /v1/webhooks/payments/dupay — Simulasi Callback Lunas dari Dupay", "POST", "/v1/webhooks/payments/dupay",
          "Simulasi webhook pembayaran SUCCESS dari Dupay Orchestrator. Pre-request script otomatis menghitung X-Dupay-Signature dari dupaySecretKey.",
          token="",
          extra_headers=[{"key": "X-Dupay-Signature", "value": "{{dupayWebhookSig}}"}],
          body={"id": "{{dupayTransactionId}}", "order_id": "{{dupayTransactionId}}", "amount": 350000, "status": "SUCCESS", "payment_method": "qris", "timestamp": 1762750000},
          prereq=[
              "const secret = pm.environment.get('dupaySecretKey') || pm.collectionVariables.get('dupaySecretKey') || '';",
              "const rawBody = pm.request.body ? pm.request.body.raw : '';",
              "const sig = CryptoJS.HmacSHA256(rawBody, secret).toString(CryptoJS.enc.Hex);",
              "pm.variables.set('dupayWebhookSig', sig);"
          ],
          tests=["pm.test('status 200', () => pm.expect(pm.response.code).to.eql(200));"]),
    extra("GET tagihan untuk sesi", "GET", "/v1/sessions/{{sessionId}}/invoice", "Tagihan (draft dibuat bila belum ada) untuk sesi selesai."),
    extra("GET foto bukti transfer", "GET", "/v1/payments/{{paymentId}}/proof", "Alamat API isi bukti transfer (payments.verify_transfer); buka dengan GET isi lampiran."),
    extra("PUT isi lampiran", "PUT", "/v1/uploads/{{attachmentId}}/content", "Isi file mentah (Body → binary, pilih file; ukuran = size_bytes tiket). Server mengenkripsi AES-256-GCM sebelum menyimpan."),
    extra("GET isi lampiran", "GET", "/v1/attachments/{{attachmentId}}/content", "Isi file asli (didekripsi server, dicatat di audit log). Rontgen butuh attachments.xray.read."),
    extra("GET realtime (SSE)", "GET", "/v1/events", "Server-Sent Events: perubahan antrian/sesi/pembayaran. Postman menampilkan stream."),
    extra("POST refresh token pasien", "POST", "/v1/auth/refresh", "Refresh untuk token pasien.", token="",
          body={"refresh_token": "{{patientRefresh}}", "device_id": "{{deviceId}}"},
          tests=["const d=(pm.response.json()||{}).data||{}; if(d.access_token){pm.collectionVariables.set('patientToken',d.access_token);pm.collectionVariables.set('patientRefresh',d.refresh_token);}"]),
]}

VARS = [
    "baseUrl", "appVersion", "deviceId",
    "username", "password", "newPassword",
    "patientPhone", "patientPassword", "verificationToken",
    "staffToken", "staffRefresh", "patientToken", "patientRefresh",
    "branchId", "serviceId", "therapistId", "roomId", "packageId",
    "bookingId", "sessionId", "invoiceId", "paymentId", "dupayTransactionId",
    "dupayBaseUrl", "dupayApiKey", "dupaySecretKey",
    "etag",
]
id_vars = sorted({v["value"].strip("{}") for f in folders.values() for it in f["item"] for v in it["request"]["url"].get("variable", [])}
                 | {v for v in STR_HINTS.values() if isinstance(v, str) and v.startswith("{{") and v.endswith("Id}}") for v in [v.strip("{}")]}
                 | {"receiptId", "paymentId", "dupayTransactionId"})

defaults = {
    "baseUrl": "http://localhost:8081",
    "appVersion": "1.0.0",
    "deviceId": "postman-1",
    "username": "demo.owner",
    "password": "Sip123456",
    "patientPhone": "082131077460",
    "patientPassword": "Sip123456",
    "branchId": "00000000-0000-0000-0001-000000000001",
    "serviceId": "00000000-0000-0000-0003-000000000001",
    "therapistId": "00000000-0000-0000-0002-000000000003",
    "roomId": "00000000-0000-0000-0001-000000000101",
    "packageId": "00000000-0000-0000-0004-000000000001",
    "dupayBaseUrl": "http://localhost:8080",
    "dupayApiKey": "pk_a02fe1ea-8f01-4b38-80a4-1cd6be4164b0",
    "dupaySecretKey": "sk_cbadd7ba-d5dc-4f00-a21c-bc5d5f2d825f",
}

collection = {
    "info": {"_postman_id": str(uuid.uuid5(uuid.NAMESPACE_URL, "onelotus-api-v1")), "name": "One Lotus API v1 (All Endpoints + Dupay PG)",
             "description": (
                 "Koleksi lengkap 173+ endpoint One Lotus Mobile Backend.\n\n"
                 "1. Pilih Environment: 'One Lotus — Lokal (8081)' atau 'One Lotus — Production Render'.\n"
                 "2. Login Staf: 'Sistem & autentikasi' → POST /v1/auth/staff/login (otomatis mengisi {{staffToken}}).\n"
                 "3. Login Pasien: 'Sistem & autentikasi' → POST /v1/auth/patient/login (otomatis mengisi {{patientToken}}).\n"
                 "4. Flow Booking & Bayar Instan (Dupay PG):\n"
                 "   - Jalankan 'Aplikasi pasien' → POST /v1/patient/bookings (otomatis menyimpan {{bookingId}}, {{sessionId}}, dan {{invoiceId}}).\n"
                 "   - Jalankan 'Aplikasi pasien' → POST /v1/patient/invoices/:id/pay (otomatis menembak Dupay /v1/charge dan menyimpan {{paymentId}} & {{dupayTransactionId}})."),
             "schema": "https://schema.getpostman.com/json/collection/v2.1.0/collection.json"},
    "item": [f for f in folders.values() if f["item"]] + [extras],
    "variable": [{"key": k, "value": defaults.get(k, "")} for k in VARS] + [{"key": k, "value": defaults.get(k, "")} for k in id_vars if k not in VARS],
}

def make_env(env_id, name, base_url):
    secret_keys = {"password", "patientPassword", "staffToken", "staffRefresh", "patientToken", "patientRefresh", "dupaySecretKey"}
    vals = []
    for k in VARS:
        v = base_url if k == "baseUrl" else defaults.get(k, "")
        vals.append({
            "key": k,
            "value": v,
            "type": "secret" if k in secret_keys else "default",
            "enabled": True,
        })
    return {
        "id": str(uuid.uuid5(uuid.NAMESPACE_URL, env_id)),
        "name": name,
        "values": vals,
        "_postman_variable_scope": "environment",
    }

env_lokal = make_env("onelotus-env-lokal", "One Lotus — Lokal (localhost:8081)", "http://localhost:8081")
env_render = make_env("onelotus-env-render", "One Lotus — Production Render", "https://backendonelotusmobile.onrender.com")

out = ROOT / "docs/postman"
out.mkdir(parents=True, exist_ok=True)
(out / "OneLotus-API-v1.postman_collection.json").write_text(json.dumps(collection, indent=2, ensure_ascii=False))
(out / "OneLotus-Lokal.postman_environment.json").write_text(json.dumps(env_lokal, indent=2, ensure_ascii=False))
(out / "OneLotus-Render.postman_environment.json").write_text(json.dumps(env_render, indent=2, ensure_ascii=False))
print(f"{count} endpoint spec + {len(extras['item'])} tambahan → {out}")
