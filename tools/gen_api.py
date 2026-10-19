"""Generator kontrak API One Lotus.
Satu sumber kebenaran → docs/openapi.yaml + docs/api-endpoints.md.
Jalankan: python3 tools/gen_api.py  (dari root onelotus-backend)
"""
import json, pathlib, re, yaml

ROOT = pathlib.Path(__file__).resolve().parents[1]

# ---------------------------------------------------------------- helpers
def s(desc=None, **kw):
    d = {'type': 'string', **kw}
    if desc: d['description'] = desc
    return d
def i(desc=None, **kw):
    d = {'type': 'integer', **kw}
    if desc: d['description'] = desc
    return d
def money(desc='Rupiah, bilangan bulat'): return {'type': 'integer', 'format': 'int64', 'description': desc}
def b(desc=None):
    d = {'type': 'boolean'}
    if desc: d['description'] = desc
    return d
def num(desc=None):
    d = {'type': 'number'}
    if desc: d['description'] = desc
    return d
uuid = {'type': 'string', 'format': 'uuid'}
dt = {'type': 'string', 'format': 'date-time'}
date = {'type': 'string', 'format': 'date'}
def e(*vals, desc=None):
    d = {'type': 'string', 'enum': list(vals)}
    if desc: d['description'] = desc
    return d
def arr(x, desc=None):
    d = {'type': 'array', 'items': x}
    if desc: d['description'] = desc
    return d
def R(name): return {'$ref': f'#/components/schemas/{name}'}
def N(x):  # nullable
    if '$ref' in x: return {'allOf': [x], 'nullable': True}
    return {**x, 'nullable': True}
def O(props, req=(), desc=None, extra=None):
    d = {'type': 'object', 'properties': props}
    if req: d['required'] = list(req)
    if desc: d['description'] = desc
    if extra is not None: d['additionalProperties'] = extra
    return d
free = {'type': 'object', 'additionalProperties': True}

ROLE = e('owner', 'admin', 'therapist', 'cashier')
SESSION_STATUS = e('pending_confirmation', 'scheduled', 'arrived', 'in_progress', 'completed', 'cancelled', 'no_show')
INVOICE_STATUS = e('draft', 'unpaid', 'awaiting_payment', 'partially_paid', 'paid', 'cancelled', 'partially_refunded', 'refunded')
PAY_METHOD = e('cash', 'qris', 'va', 'transfer_manual', 'package', 'points', 'payment_link', 'ewallet')
PAY_STATUS = e('pending', 'succeeded', 'failed', 'expired', 'awaiting_verification', 'rejected', 'cancelled')
ERROR_CODES = ['validation', 'auth_expired', 'auth_invalid', 'account_locked', 'account_inactive', 'password_change_required',
               'forbidden', 'not_found', 'conflict', 'duplicate_patient', 'edit_conflict', 'invalid_transition', 'slot_unavailable',
               'rate_limited', 'maintenance', 'app_outdated', 'idempotency_mismatch', 'checkin_out_of_range', 'qris_expired',
               'payment_failed', 'payment_pending_unknown', 'payment_double_guard', 'package_empty', 'points_insufficient',
               'discount_needs_approval', 'transfer_pending_verify', 'refund_not_supported', 'cash_closed', 'wa_send_failed',
               'upload_failed', 'server_error']

# ---------------------------------------------------------------- schemas
SC = {}
SC['Error'] = O({'error': O({
    'code': e(*ERROR_CODES, desc='Kode tetap; FE memetakan ke tampilan §12.4'),
    'message': s('Pesan Bahasa Indonesia siap tampil (§12.3)'),
    'fields': O({}, desc='Error per field untuk code=validation: {"phone":"Nomor HP belum lengkap"}', extra={'type': 'string'}),
    'details': free,
    'ref': s('Kode referensi log, mis. OL-7F3A', example='OL-7F3A')}, ['code', 'message', 'ref'])}, ['error'])
SC['PageInfo'] = O({'next_cursor': N(s()), 'has_more': b(), 'total': N(i('Hanya bila ?with_total=true'))}, ['has_more'])
SC['Money'] = money()
SC['AppConfig'] = O({
    'min_version': O({'staff': s(), 'patient': s()}), 'latest_version': O({'staff': s(), 'patient': s()}),
    'release_notes': arr(s()), 'maintenance': O({'active': b(), 'message': N(s()), 'until': N(dt)}),
    'server_time': dt, 'policy_version': s(),
    'limits': O({'attachment_max_mb': i(), 'attachments_per_session': i(), 'voice_max_sec': i(), 'qris_expiry_min': i()})})
SC['LoginRequest'] = O({'username': s(minLength=4, maxLength=30), 'password': s(minLength=1), 'device_id': s(), 'device_name': s(),
                        'platform': e('android', 'ios', 'web'), 'app_version': s(), 'remember_device': b()},
                       ['username', 'password', 'device_id', 'platform'])
SC['TokenPair'] = O({'access_token': s('JWT, berlaku 15 menit'), 'access_expires_at': dt, 'refresh_token': s('Opaque, rotasi tiap pakai, 30 hari'),
                     'refresh_expires_at': dt, 'must_change_password': b()}, ['access_token', 'refresh_token'])
SC['RoleAssignment'] = O({'branch_id': uuid, 'branch_name': s(), 'role': ROLE}, ['branch_id', 'role'])
SC['Me'] = O({'id': uuid, 'name': s(), 'username': s(), 'photo_url': N(s()), 'roles': arr(R('RoleAssignment')),
              'must_change_password': b(), 'permissions': arr(s(), 'Daftar izin efektif untuk peran & cabang aktif (X-Branch-Id + X-Role)')},
             ['id', 'name', 'roles'])
SC['FirstLogin'] = O({'new_password': s(minLength=8), 'notification_permission': b()}, ['new_password'])
SC['ChangePassword'] = O({'old_password': s(), 'new_password': s(minLength=8)}, ['old_password', 'new_password'])
SC['DeviceRegistration'] = O({'push_token': s(), 'platform': e('android', 'ios')}, ['push_token', 'platform'])
SC['OtpRequest'] = O({'phone': s('08… atau +62…'), 'purpose': e('patient_login', 'change_phone', 'delete_account')}, ['phone', 'purpose'])
SC['OtpVerify'] = O({'phone': s(), 'code': s(pattern='^[0-9]{6}$'), 'device_id': s(), 'platform': e('android', 'ios')}, ['phone', 'code', 'device_id'])
SC['PatientAuthResult'] = O({'tokens': R('TokenPair'), 'link_status': e('linked', 'needs_confirmation', 'multiple_matches', 'not_found'),
                             'candidates': arr(O({'candidate_id': s('Token sementara'), 'masked_name': s(example='Ri** Se*******')}))}, ['tokens', 'link_status'])
SC['PatientLink'] = O({'candidate_id': N(s()), 'birth_date': date}, ['birth_date'])
SC['Branch'] = O({'id': uuid, 'code': s(), 'name': s(), 'address': s(), 'lat': num(), 'lng': num(), 'phone_wa': N(s()),
                  'opening_hours': free, 'checkin_radius_m': i(), 'transport_rate_per_km': money(), 'is_active': b(),
                  'rooms': arr(R('Room'))}, ['id', 'code', 'name'])
SC['Room'] = O({'id': uuid, 'name': s(), 'capacity': i(), 'is_active': b()}, ['id', 'name'])
SC['Staff'] = O({'id': uuid, 'name': s(), 'username': s(), 'phone': N(s()), 'status': e('active', 'inactive'),
                 'roles': arr(R('RoleAssignment')), 'last_login_at': N(dt)}, ['id', 'name', 'username', 'status'])
SC['StaffInput'] = O({'name': s(minLength=2, maxLength=100), 'username': s(pattern='^[a-z0-9.]{4,30}$'), 'phone': N(s()),
                      'roles': arr(O({'branch_id': uuid, 'role': ROLE}, ['branch_id', 'role']))}, ['name', 'username', 'roles'])
SC['StaffCreated'] = O({'staff': R('Staff'), 'temporary_password': s('Ditampilkan sekali')}, ['staff', 'temporary_password'])
SC['Service'] = O({'id': uuid, 'name': s(), 'category': N(s()), 'duration_min': i(), 'price': money(), 'price_per_extra_point': money(),
                   'injury_surcharge': money(), 'member_price': N(money()), 'home_visit_allowed': b(), 'branch_ids': arr(uuid),
                   'is_active': b(), 'version': i()}, ['id', 'name', 'duration_min', 'price'])
SC['Package'] = O({'id': uuid, 'name': s(), 'service_ids': arr(uuid), 'session_count': i(), 'valid_days': i(), 'price': money(),
                   'savings_vs_single': money('Hemat dibanding bayar per sesi'), 'branch_ids': arr(uuid), 'is_active': b()},
                  ['id', 'name', 'session_count', 'valid_days', 'price'])
SC['PatientListItem'] = O({'id': uuid, 'number': i(), 'name': s(), 'age': i(), 'gender': e('male', 'female'),
                           'phone_masked': N(s('Mis. ••••4417; nomor penuh hanya untuk peran berwenang')),
                           'last_visit_at': N(dt), 'active_injury': N(s()), 'active_package': N(O({'name': s(), 'remaining': i()})),
                           'has_unpaid': b(), 'is_archived': b()}, ['id', 'number', 'name'])
SC['Patient'] = O({'id': uuid, 'number': i('Tampil sebagai #0412'), 'name': s(), 'birth_date': date, 'birth_place': N(s()),
                   'gender': e('male', 'female'), 'phone': N(s('Disamarkan sesuai §7/§10 bila tidak berwenang')), 'address': N(s()),
                   'address_lat': N(num()), 'address_lng': N(num()), 'emergency_contact': N(O({'name': s(), 'phone': s(), 'relation': s()})),
                   'height_cm': N(i()), 'weight_kg': N(num()), 'occupation': N(s()), 'hobby': N(s()), 'referral_source': N(s()),
                   'medical_alert': N(s()), 'home_branch_id': N(uuid), 'promo_opt_in': b(), 'is_archived': b(),
                   'consent': N(R('Consent')), 'created_at': dt, 'updated_at': dt, 'version': i()},
                  ['id', 'number', 'name', 'birth_date', 'gender', 'version'])
SC['PatientInput'] = O({'name': s(minLength=2, maxLength=100), 'birth_date': date, 'birth_place': N(s()), 'gender': e('male', 'female'),
                        'phone': s('08… / +62…, 10–14 digit'), 'address': N(s()), 'address_lat': N(num()), 'address_lng': N(num()),
                        'emergency_contact': N(free), 'height_cm': N(i(minimum=50, maximum=250)), 'weight_kg': N(num()),
                        'occupation': N(s()), 'hobby': N(s()), 'referral_source': N(s()), 'medical_alert': N(s()),
                        'consent': N(R('ConsentInput')), 'force_create': b('true = abaikan peringatan duplicate_patient')},
                       ['name', 'birth_date', 'gender', 'phone'])
SC['Consent'] = O({'policy_version': s(), 'health_data': b(), 'reminders': b(), 'promo': b(), 'accepted_at': dt, 'source': s()})
SC['ConsentInput'] = O({'policy_version': s(), 'health_data': b(), 'reminders': b(), 'promo': b()}, ['policy_version', 'health_data', 'reminders'])
SC['DuplicateCandidate'] = O({'patient': R('PatientListItem'), 'match_on': arr(e('name_birth_date', 'phone'))}, ['patient', 'match_on'])
SC['MergeRequest'] = O({'source_patient_id': uuid, 'keep_fields_from_source': arr(s())}, ['source_patient_id'])
SC['Injury'] = O({'id': uuid, 'title': s(), 'cause': N(e('sport', 'fall', 'work', 'accident', 'other')), 'duration_value': N(i()),
                  'duration_unit': N(e('day', 'week', 'month', 'year')), 'first_seen_on': date, 'resolved_on': N(date)}, ['id', 'title'])
SC['PatientOverview'] = O({'patient': R('Patient'), 'injuries': arr(R('Injury')), 'pain_trend': arr(O({'date': date, 'before': i(), 'after': N(i())})),
                           'packages': arr(R('PackageOwnership')), 'active_program': N(O({'id': uuid, 'adherence_pct': i(), 'ends_on': date})),
                           'points_balance': i(), 'unpaid_total': money(), 'upcoming_sessions': arr(R('Session')),
                           'flags': arr(e('pain_reported_by_patient', 'package_low', 'inactive_30d', 'unpaid_over_7d'))}, ['patient'])
SC['LegacyRecord'] = O({'id': i(), 'record_date': N(date), 'complaint': N(s()), 'cause': N(s()), 'injury_duration': N(s()), 'analysis': N(s()),
                        'treatment': N(s()), 'area': N(s()), 'calming_area': N(s()), 'conclusion': N(s()), 'therapist_name': N(s()), 'xray_url': N(s())})
SC['IntakeSubmissionInput'] = O({'branch_token': s('Token dari QR cabang'), 'name': s(), 'birth_date': date, 'birth_place': N(s()),
                                 'gender': e('male', 'female'), 'phone': s(), 'address': N(s()), 'occupation': N(s()), 'hobby': N(s()),
                                 'height_cm': N(i()), 'weight_kg': N(num()), 'complaint': s(), 'cause': N(s()),
                                 'injury_duration_value': N(i()), 'injury_duration_unit': N(e('day', 'week', 'month', 'year')),
                                 'xray_upload_ids': arr(uuid, 'Maks 3, dari POST /v1/public/intake/uploads'), 'consent': R('ConsentInput')},
                                ['branch_token', 'name', 'birth_date', 'gender', 'phone', 'complaint', 'consent'])
SC['IntakeReceipt'] = O({'queue_number': s(example='A-07'), 'submitted_at': dt}, ['queue_number'])
SC['IntakeSubmission'] = O({'id': uuid, 'queue_number': s(), 'status': e('new', 'processed', 'merged', 'rejected'), 'submitted_at': dt,
                            'payload': R('IntakeSubmissionInput'), 'duplicates': arr(R('DuplicateCandidate')), 'patient_id': N(uuid),
                            'overdue': b('Belum diproses > 24 jam')}, ['id', 'queue_number', 'status'])
SC['IntakeProcess'] = O({'action': e('create_patient', 'link_existing', 'reject'), 'patient': N(R('PatientInput')),
                         'existing_patient_id': N(uuid), 'reason': N(s()), 'then': N(e('schedule', 'mark_arrived_walk_in'))}, ['action'])
SC['Slot'] = O({'start': dt, 'end': dt, 'therapist_ids': arr(uuid), 'room_id': N(uuid), 'available': b()}, ['start', 'end', 'available'])
SC['Session'] = O({'id': uuid, 'branch_id': uuid, 'patient': R('PatientListItem'), 'service': O({'id': uuid, 'name': s(), 'duration_min': i()}),
                   'therapist': N(O({'id': uuid, 'name': s()})), 'room': N(R('Room')), 'location_type': e('clinic', 'home_visit'),
                   'address': N(O({'text': s(), 'lat': num(), 'lng': num(), 'landmark': N(s())})), 'scheduled_start': dt, 'scheduled_end': dt,
                   'status': SESSION_STATUS, 'status_reason': N(s()), 'is_walk_in': b(), 'is_new_patient': b(), 'is_late': b(),
                   'changed_since_seen': b('Kartu bertanda "Diubah"'), 'payment_status': N(INVOICE_STATUS), 'record_complete': b(),
                   'started_at': N(dt), 'ended_at': N(dt), 'needs_action': b(), 'version': i()},
                  ['id', 'patient', 'service', 'scheduled_start', 'status', 'version'])
SC['SessionCreate'] = O({'id': N(uuid), 'patient_id': uuid, 'service_id': uuid, 'location_type': e('clinic', 'home_visit'), 'room_id': N(uuid),
                         'address_id': N(uuid), 'address': N(free), 'therapist_id': N(uuid), 'any_therapist': b(), 'start': dt,
                         'walk_in': b('true → langsung status arrived'), 'note': N(s()), 'notify_patient': b()},
                        ['patient_id', 'service_id', 'location_type', 'start'])
SC['SessionUpdate'] = O({'start': dt, 'therapist_id': N(uuid), 'room_id': N(uuid), 'note': N(s()), 'notify_patient': b()})
SC['SessionTransition'] = O({'action': e('confirm', 'arrive', 'start', 'complete', 'cancel', 'no_show'), 'reason': N(s('Wajib untuk cancel & no_show')),
                             'at': N(dt)}, ['action'])
SC['BulkReassign'] = O({'items': arr(O({'session_id': uuid, 'therapist_id': N(uuid), 'start': N(dt)}, ['session_id'])),
                        'notify_patients': b(), 'message_preview_only': b()}, ['items'])
SC['RescheduleRequest'] = O({'reason': s(), 'proposed_start': N(dt)}, ['reason'])
SC['AvailabilityBlock'] = O({'id': uuid, 'starts_at': dt, 'ends_at': dt, 'rrule': N(s()), 'reason': N(s())}, ['starts_at', 'ends_at'])
SC['WeekSchedule'] = O({'days': arr(O({'date': date, 'opening': arr(arr(s())), 'sessions': arr(R('Session')),
                                       'blocks': arr(R('AvailabilityBlock')), 'leave': N(R('LeaveRequest'))}))})
SC['LeaveRequest'] = O({'id': uuid, 'starts_at': dt, 'ends_at': dt, 'all_day': b(), 'reason_code': s(), 'note': N(s()),
                        'status': e('pending', 'approved', 'rejected', 'cancelled'), 'affected_sessions': i()}, ['starts_at', 'ends_at', 'reason_code'])
SC['Booking'] = O({'id': uuid, 'source': e('patient_app', 'website', 'staff'), 'patient': N(R('PatientListItem')),
                   'guest': N(O({'name': s(), 'phone': s()})), 'service': O({'id': uuid, 'name': s()}), 'branch_id': uuid,
                   'location_type': e('clinic', 'home_visit'), 'requested_start': dt, 'proposed_start': N(dt), 'note': N(s()),
                   'status': e('pending', 'accepted', 'proposed', 'rejected', 'expired', 'cancelled'), 'dp_status': N(INVOICE_STATUS),
                   'slot_still_free': b(), 'session_id': N(uuid), 'created_at': dt}, ['id', 'source', 'status', 'requested_start'])
SC['BookingCreate'] = O({'service_id': uuid, 'branch_id': uuid, 'location_type': e('clinic', 'home_visit'), 'address_id': N(uuid),
                         'preferred_therapist_id': N(uuid), 'start': dt, 'note': N(s()), 'voucher_code': N(s()), 'use_points': N(i())},
                        ['service_id', 'branch_id', 'location_type', 'start'])
SC['PublicBookingCreate'] = O({'name': s(), 'phone': s(), 'service_id': uuid, 'branch_id': uuid, 'start': dt, 'complaint': N(s()),
                               'captcha_token': s()}, ['name', 'phone', 'service_id', 'branch_id', 'start', 'captcha_token'])
SC['BookingDecision'] = O({'proposed_start': N(dt), 'therapist_id': N(uuid), 'room_id': N(uuid), 'reason': N(s())})
SC['BodyAreaMark'] = O({'area_code': s(example='lower-back'), 'side': e('l', 'r', 'c', desc='Sisi PASIEN'), 'mode': e('treated', 'calming')},
                       ['area_code', 'side', 'mode'])
SC['SessionRecord'] = O({'session_id': uuid, 'complaint': s(), 'injury_id': N(uuid), 'cause': N(e('sport', 'fall', 'work', 'accident', 'other')),
                         'cause_note': N(s()), 'injury_duration_value': N(i()), 'injury_duration_unit': N(e('day', 'week', 'month', 'year')),
                         'body_areas': arr(R('BodyAreaMark')), 'pain_before': N(i(minimum=0, maximum=10)), 'pain_after': N(i(minimum=0, maximum=10)),
                         'analysis': N(s('INTERNAL — tidak pernah muncul di endpoint pasien')), 'treatments': arr(s()), 'treatment_note': N(s()),
                         'conclusion': N(s()), 'extra_points': i(minimum=0), 'injury_surcharge': b(), 'attachments': arr(R('Attachment')),
                         'created_by': O({'id': uuid, 'name': s()}), 'editable_until': N(dt), 'summary_sent_at': N(dt), 'version': i(),
                         'updated_at': dt}, ['session_id', 'complaint', 'version'])
SC['SessionRecordInput'] = O({'complaint': s(), 'injury_id': N(uuid), 'new_injury_title': N(s()), 'cause': N(e('sport', 'fall', 'work', 'accident', 'other')),
                              'cause_note': N(s()), 'injury_duration_value': N(i()), 'injury_duration_unit': N(e('day', 'week', 'month', 'year')),
                              'body_areas': arr(R('BodyAreaMark')), 'pain_before': N(i(minimum=0, maximum=10)), 'pain_after': N(i(minimum=0, maximum=10)),
                              'analysis': N(s()), 'treatments': arr(s()), 'treatment_note': N(s()), 'conclusion': N(s()),
                              'extra_points': i(minimum=0), 'injury_surcharge': b(), 'client_updated_at': N(dt)}, ['complaint'])
SC['Addendum'] = O({'text': s(minLength=1)}, ['text'])
SC['Revision'] = O({'id': i(), 'kind': e('edit', 'addendum', 'conflict_copy', 'delete'), 'version': N(i()), 'snapshot': free,
                    'actor': O({'id': uuid, 'name': s()}), 'at': dt}, ['id', 'kind', 'at'])
SC['EditConflict'] = O({'error': R('Error'), 'server': R('SessionRecord')}, desc='Body 409 edit_conflict: versi server untuk dipilih (ST-09)')
SC['Attachment'] = O({'id': uuid, 'kind': e('xray', 'photo', 'voice', 'document', 'video', 'transfer_proof'), 'mime': s(), 'size_bytes': i(),
                      'duration_sec': N(i()), 'status': e('pending', 'uploaded', 'failed'), 'thumb_url': N(s()), 'created_at': dt}, ['id', 'kind', 'status'])
SC['UploadRequest'] = O({'id': N(uuid), 'owner_type': e('session', 'patient', 'payment', 'home_visit', 'exercise', 'refund'), 'owner_id': uuid,
                         'kind': e('xray', 'photo', 'voice', 'document', 'video', 'transfer_proof'), 'mime': s(), 'size_bytes': i(),
                         'duration_sec': N(i()), 'file_name': N(s())}, ['owner_type', 'owner_id', 'kind', 'mime', 'size_bytes'])
SC['UploadTicket'] = O({'attachment_id': uuid, 'upload_url': s('Signed upload URL Supabase Storage, berlaku 10 menit'), 'method': e('PUT'),
                        'headers': O({}, extra={'type': 'string'}), 'expires_at': dt}, ['attachment_id', 'upload_url'])
SC['SignedUrl'] = O({'url': s(), 'expires_at': dt}, ['url'])
SC['HomeVisit'] = O({'session': R('Session'), 'medical_alert': N(s()), 'contact_phone_masked': s(), 'call_via': s('Nomor klinik/relay'),
                     'distance_km': N(num()), 'transport_fee': money(), 'checklist': arr(O({'item': s(), 'checked': b()})),
                     'checkin_at': N(dt), 'checkout_at': N(dt), 'cancelled_on_site': b()}, ['session'])
SC['CheckIn'] = O({'lat': num(), 'lng': num(), 'accuracy_m': num(), 'manual_reason': N(s('Wajib bila di luar radius / akurasi >100 m')),
                   'at': N(dt)}, ['lat', 'lng', 'accuracy_m'])
SC['CancelOnSite'] = O({'reason': s(), 'photo_attachment_id': N(uuid)}, ['reason'])
SC['InvoiceItem'] = O({'id': uuid, 'kind': e('service', 'extra_point', 'injury_surcharge', 'transport', 'package', 'adjustment'),
                       'service_id': N(uuid), 'package_id': N(uuid), 'description': s(), 'qty': i(), 'unit_price': money(), 'amount': money()},
                      ['kind', 'description', 'qty', 'unit_price', 'amount'])
SC['Invoice'] = O({'id': uuid, 'number': N(s(example='INV-PST-2610-00123')), 'kind': e('session', 'package', 'booking_dp', 'manual'),
                   'status': INVOICE_STATUS, 'patient': R('PatientListItem'), 'session': N(O({'id': uuid, 'date': dt, 'therapist_name': s()})),
                   'items': arr(R('InvoiceItem')),
                   'breakdown': O({'subtotal': money(), 'member_discount': money(), 'voucher_code': N(s()), 'voucher_discount': money(),
                                   'manual_discount': money(), 'manual_discount_status': e('none', 'pending_approval', 'approved', 'rejected'),
                                   'points_used': i(), 'points_discount': money(), 'total': money(), 'paid': money(), 'refunded': money(),
                                   'balance': money()}, desc='Urutan potongan §6.4.4'),
                   'payments': arr(R('Payment')), 'receipt_id': N(uuid), 'issued_at': N(dt), 'paid_at': N(dt), 'version': i()},
                  ['id', 'kind', 'status', 'items', 'breakdown', 'version'])
SC['InvoiceCreate'] = O({'kind': e('package', 'manual'), 'patient_id': uuid, 'package_id': N(uuid), 'starts_on': N(date),
                         'items': arr(O({'service_id': uuid, 'qty': i()}))}, ['kind', 'patient_id'])
SC['InvoiceUpdate'] = O({'items': arr(O({'kind': e('service', 'extra_point', 'injury_surcharge', 'transport', 'adjustment'),
                                         'service_id': N(uuid), 'qty': i(), 'description': N(s())}, ['kind'])),
                         'voucher_code': N(s()), 'manual_discount': N(O({'type': e('percent', 'amount'), 'value': i(), 'reason': s()}, ['type', 'value', 'reason'])),
                         'points_to_use': N(i())})
SC['PaymentCreate'] = O({'id': N(uuid), 'method': PAY_METHOD, 'amount': money('≤ sisa tagihan'),
                         'cash_received': N(money()), 'package_ownership_id': N(uuid), 'points': N(i()), 'va_bank': N(e('bca', 'bni', 'bri', 'mandiri', 'permata')),
                         'ewallet': N(e('gopay', 'ovo', 'dana', 'shopeepay')), 'bank_name': N(s()), 'proof_attachment_id': N(uuid),
                         'collected_at_location': e('clinic', 'home_visit', 'online'), 'offline_created_at': N(dt)},
                        ['method', 'amount'])
SC['Payment'] = O({'id': uuid, 'invoice_id': uuid, 'method': PAY_METHOD, 'amount': money(), 'status': PAY_STATUS,
                   'cash_received': N(money()), 'change_given': N(money()), 'qr_string': N(s('Untuk QrisPanel')), 'va_bank': N(s()), 'va_number': N(s()),
                   'payment_url': N(s()), 'expires_at': N(dt), 'gateway_ref': N(s()), 'package_remaining_after': N(i()),
                   'collected_by': N(O({'id': uuid, 'name': s()})), 'paid_at': N(dt), 'created_at': dt}, ['id', 'method', 'amount', 'status'])
SC['PaymentResult'] = O({'payment': R('Payment'), 'invoice': R('Invoice'), 'receipt': N(R('Receipt'))}, ['payment', 'invoice'])
SC['VerifyDecision'] = O({'decision': e('approve', 'reject'), 'reason': N(s())}, ['decision'])
SC['Receipt'] = O({'id': uuid, 'number': s(example='STR-PST-02841'), 'issued_at': dt, 'branch': O({'name': s(), 'address': s()}),
                   'patient': O({'name': s(), 'number': i()}), 'therapist_name': N(s()), 'items': arr(R('InvoiceItem')),
                   'breakdown': free, 'payments': arr(O({'method': s(), 'amount': money(), 'ref': N(s())})), 'change_given': N(money()),
                   'package_remaining': N(i()), 'points_earned': i(), 'collected_by': s(), 'pdf_url': N(s()), 'last_sent_at': N(dt)},
                  ['id', 'number', 'issued_at'])
SC['RefundCreate'] = O({'kind': e('full', 'partial'), 'amount': money(), 'item_ids': arr(uuid), 'reason_code': s(), 'note': N(s()),
                        'method': e('gateway', 'cash', 'transfer_manual', 'package_quota', 'points'), 'proof_attachment_id': N(uuid)},
                       ['kind', 'amount', 'reason_code', 'method'])
SC['Refund'] = O({'id': uuid, 'invoice_id': uuid, 'kind': e('full', 'partial'), 'amount': money(), 'method': s(),
                  'status': e('requested', 'approved', 'rejected', 'processed'),
                  'impact': O({'package_sessions_returned': i(), 'points_returned': i(), 'points_revoked': i(), 'commission_delta': money()}),
                  'approval_id': N(uuid), 'created_at': dt}, ['id', 'amount', 'status'])
SC['PackageOwnership'] = O({'id': uuid, 'package': O({'id': uuid, 'name': s()}), 'sessions_total': i(), 'sessions_used': i(), 'remaining': i(),
                            'starts_on': date, 'expires_on': date, 'status': e('pending_payment', 'active', 'exhausted', 'expired', 'refunded')},
                           ['id', 'remaining', 'status'])
SC['PointsSummary'] = O({'balance': i(), 'value_rupiah': money(), 'expiring': arr(O({'points': i(), 'expires_at': dt})),
                         'history': arr(O({'delta': i(), 'reason': s(), 'at': dt})), 'referral_code': N(s()), 'referrals_rewarded': i()}, ['balance'])
SC['CashCarried'] = O({'date': date, 'total': money(), 'status': e('carried', 'handed_over', 'received', 'received_with_diff'),
                       'transactions': arr(O({'payment_id': uuid, 'patient_name': s(), 'amount': money(), 'at': dt})),
                       'handover_id': N(uuid)}, ['date', 'total', 'status'])
SC['CashHandover'] = O({'id': uuid, 'therapist': O({'id': uuid, 'name': s()}), 'business_date': date, 'amount_expected': money(),
                        'amount_received': N(money()), 'status': e('carried', 'handed_over', 'received', 'received_with_diff'),
                        'cashier_id': N(uuid), 'note': N(s())}, ['id', 'amount_expected', 'status'])
SC['HandoverCreate'] = O({'business_date': date, 'cashier_id': uuid}, ['business_date', 'cashier_id'])
SC['HandoverReceive'] = O({'amount_received': money(), 'note': N(s('Wajib bila selisih'))}, ['amount_received'])
SC['CashClosingPreview'] = O({'business_date': date, 'expected': O({}, extra=money()), 'therapist_cash': arr(R('CashHandover')),
                              'open_gateway_payments': arr(R('Payment')), 'can_close': b(), 'blocking_reason': N(s())}, ['business_date', 'expected', 'can_close'])
SC['CashClosingCreate'] = O({'business_date': date, 'counted_cash': money(), 'note': N(s())}, ['business_date', 'counted_cash'])
SC['CashClosing'] = O({'id': uuid, 'business_date': date, 'expected': O({}, extra=money()), 'counted_cash': money(), 'difference': money(),
                       'note': N(s()), 'closed_by': O({'id': uuid, 'name': s()}), 'closed_at': dt}, ['id', 'business_date', 'difference'])
SC['Receivable'] = O({'invoice_id': uuid, 'patient': R('PatientListItem'), 'balance': money(), 'age_days': i(), 'last_reminded_at': N(dt)},
                     ['invoice_id', 'balance', 'age_days'])
SC['RemindRequest'] = O({'invoice_ids': arr(uuid), 'template_key': N(s())}, ['invoice_ids'])
SC['Commission'] = O({'id': uuid, 'session_id': N(uuid), 'date': date, 'patient_initials': s(), 'service_name': s(), 'amount': money(),
                      'status': e('estimated', 'approved', 'paid'), 'is_correction': b()}, ['id', 'amount', 'status'])
SC['CommissionSummary'] = O({'period': s(example='2026-10'), 'staff': O({'id': uuid, 'name': s()}), 'sessions': i(), 'home_visits': i(),
                             'total': money(), 'adjustments': money(), 'status': e('estimated', 'approved', 'paid'),
                             'items': arr(R('Commission'))}, ['period', 'total', 'status'])
SC['CommissionAction'] = O({'period': s(), 'staff_ids': arr(uuid, 'Kosong = semua'), 'paid_on': N(date), 'note': N(s())}, ['period'])
SC['Approval'] = O({'id': uuid, 'type': e('leave', 'refund', 'manual_discount', 'commission', 'password_reset', 'cash_difference',
                                          'exercise_proposal', 'transfer_verification'),
                    'status': e('pending', 'approved', 'rejected'), 'subject_type': s(), 'subject_id': uuid, 'payload': free,
                    'requested_by': N(O({'id': uuid, 'name': s()})), 'created_at': dt, 'decided_at': N(dt), 'reason': N(s())},
                   ['id', 'type', 'status'])
SC['ApprovalDecision'] = O({'decision': e('approve', 'reject'), 'reason': N(s('Wajib bila reject'))}, ['decision'])
SC['ApprovalResult'] = O({'approval': R('Approval'), 'temporary_password': N(s('Hanya untuk password_reset, tampil sekali'))}, ['approval'])
SC['Notification'] = O({'id': uuid, 'type': s(example='session.patient_arrived'), 'title': s(), 'body': s(), 'deep_link': N(s()),
                        'data': free, 'read_at': N(dt), 'created_at': dt}, ['id', 'type', 'title', 'created_at'])
SC['NotificationSettings'] = O({'types': arr(O({'type': s(), 'label': s(), 'enabled': b(), 'locked': b('Tidak bisa dimatikan')})),
                                'quiet_hours': O({'enabled': b(), 'start': s(example='21:00'), 'end': s(example='07:00')})})
SC['SearchResult'] = O({'patients': arr(R('PatientListItem')), 'sessions_today': arr(R('Session')),
                        'transactions': arr(O({'invoice_id': uuid, 'number': s(), 'patient_name': s(), 'total': money(), 'status': INVOICE_STATUS}))})
SC['ReportSummary'] = O({'period': O({'from': date, 'to': date}), 'branch_id': N(uuid), 'updated_at': dt,
                         'revenue': O({'total': money(), 'delta_pct': num(), 'series': arr(O({'label': s(), 'value': money()}))}),
                         'returning_patients_pct': num(), 'slot_utilization_pct': num(),
                         'sessions_by_therapist': arr(O({'staff_id': uuid, 'name': s(), 'sessions': i()})),
                         'alerts': arr(O({'kind': e('inactive_patients', 'receivables_over_7d', 'cash_difference', 'pending_approvals'),
                                          'count': i(), 'amount': N(money()), 'deep_link': s()}))}, ['period', 'revenue'])
SC['ReportTable'] = O({'columns': arr(O({'key': s(), 'label': s(), 'type': e('text', 'money', 'number', 'percent', 'date')})),
                       'rows': arr(free), 'totals': free, 'chart': N(free)}, ['columns', 'rows'])
SC['ExportRequest'] = O({'report': e('revenue', 'top_services', 'therapist_performance', 'retention', 'home_visit', 'packages',
                                     'receivables', 'refunds_discounts', 'patients', 'commissions'),
                         'from': date, 'to': date, 'branch_id': N(uuid), 'format': e('pdf', 'xlsx'), 'include_contacts': b(),
                         'reason': N(s('Wajib bila include_contacts'))}, ['report', 'from', 'to', 'format'])
SC['Export'] = O({'id': uuid, 'status': e('queued', 'processing', 'ready', 'failed'), 'download_url': N(s()), 'created_at': dt}, ['id', 'status'])
SC['AuditLog'] = O({'id': i(), 'at': dt, 'actor': N(O({'type': s(), 'id': uuid, 'name': s()})), 'action': s(), 'object_type': s(),
                    'object_id': N(s()), 'patient_id': N(uuid), 'device_id': N(s()), 'meta': free}, ['id', 'at', 'action'])
SC['Voucher'] = O({'id': uuid, 'code': s(pattern='^[A-Z0-9]{3,20}$'), 'type': e('percent', 'amount'), 'value': i(), 'min_amount': money(),
                   'service_ids': arr(uuid), 'branch_ids': arr(uuid), 'starts_at': dt, 'ends_at': dt, 'quota_total': N(i()),
                   'quota_per_patient': N(i()), 'is_active': b(), 'usage': O({'count': i(), 'total_discount': money()})},
                  ['code', 'type', 'value', 'starts_at', 'ends_at'])
SC['CommissionRule'] = O({'id': uuid, 'scope': e('service', 'home_visit', 'extra_point'), 'service_id': N(uuid), 'staff_id': N(uuid),
                          'type': e('percent', 'amount'), 'value': i(), 'effective_from': date}, ['scope', 'type', 'value', 'effective_from'])
SC['PointsRules'] = O({'earn_per_rupiah': money('Dapat 1 poin per Rp…'), 'point_value': money('Nilai 1 poin'), 'max_redeem_percent': i(),
                       'expiry_days': i(), 'referral_reward_referrer': i(), 'referral_reward_referee': i()})
SC['Template'] = O({'id': uuid, 'kind': e('treatment', 'analysis_quick', 'conclusion_quick', 'equipment_checklist', 'wa_message'),
                    'service_id': N(uuid), 'key': s(), 'title': s(), 'content': free, 'variables': arr(s()), 'is_active': b()}, ['kind', 'key', 'title', 'content'])
SC['BodyArea'] = O({'code': s(), 'name': s()}, ['code', 'name'])
SC['Exercise'] = O({'id': uuid, 'name': s(), 'body_area_codes': arr(s()), 'level': N(e('easy', 'medium', 'hard')), 'video_url': N(s()),
                    'steps': arr(s()), 'default_sets': N(i()), 'default_reps': N(i()), 'default_duration_sec': N(i()), 'warnings': N(s()),
                    'status': e('proposed', 'approved', 'rejected', 'archived')}, ['id', 'name'])
SC['ExerciseProgramInput'] = O({'session_id': N(uuid), 'starts_on': date, 'ends_on': date, 'note': N(s()),
                                'items': arr(O({'exercise_id': uuid, 'sets': N(i()), 'reps': N(i()), 'duration_sec': N(i()), 'per_day': i()}, ['exercise_id']))},
                               ['starts_on', 'ends_on', 'items'])
SC['ExerciseProgram'] = O({'id': uuid, 'starts_on': date, 'ends_on': date, 'note': N(s()), 'status': e('active', 'ended', 'cancelled'),
                           'therapist_name': s(), 'adherence_week_pct': i(),
                           'items': arr(O({'id': uuid, 'exercise': R('Exercise'), 'sets': N(i()), 'reps': N(i()), 'duration_sec': N(i()),
                                           'per_day': i(), 'done_today': b()}))}, ['id', 'items'])
SC['ExerciseLogInput'] = O({'program_item_id': uuid, 'date': date, 'done': b(), 'note': N(s(maxLength=300))}, ['program_item_id', 'date', 'done'])
SC['Announcement'] = O({'id': uuid, 'title': s(), 'body': s(), 'roles': arr(ROLE), 'branch_ids': arr(uuid), 'send_at': dt}, ['title', 'body', 'roles'])
SC['Settlement'] = O({'id': uuid, 'date': date, 'gateway': e('tripay'), 'gateway_ref': s(), 'payment_id': N(uuid), 'gross': money(),
                      'mdr': money(), 'net': money(), 'match_status': e('matched', 'mismatch', 'unsettled', 'checked'), 'checked_note': N(s())},
                     ['id', 'gross', 'match_status'])
SC['CampaignInput'] = O({'segment': O({'type': e('inactive_days', 'package_low', 'receivables'), 'days': N(i())}, ['type']),
                         'template_id': uuid, 'exclude_patient_ids': arr(uuid)}, ['segment', 'template_id'])
SC['CampaignPreview'] = O({'recipient_count': i(), 'skipped': O({'opted_out': i(), 'reminded_last_7d': i()}),
                           'sample_message': s(), 'recipients': arr(R('PatientListItem'))}, ['recipient_count'])
SC['PatientHome'] = O({'greeting_name': s(), 'next_session': N(R('Session')), 'recovery': arr(O({'injury': R('Injury'), 'progress_pct': i(),
                       'pain_first': N(i()), 'pain_last': N(i()), 'sessions': i()})), 'today_exercises': arr(O({'program_item_id': uuid,
                       'name': s(), 'dose': s(), 'done': b()})), 'points': i(), 'unpaid': N(O({'invoice_id': uuid, 'balance': money()})),
                       'package_low': N(R('PackageOwnership')), 'is_new_patient': b()})
SC['PatientSessionSummary'] = O({'session_id': uuid, 'date': dt, 'therapist_name': s(), 'service_name': s(), 'body_areas': arr(R('BodyAreaMark')),
                                 'pain_before': N(i()), 'pain_after': N(i()), 'treatments': arr(s()), 'conclusion': N(s()),
                                 'exercise_program_id': N(uuid)}, ['session_id', 'date'], desc='Versi pasien — TANPA analysis')
SC['PatientProfileUpdate'] = O({'name': s(), 'birth_place': N(s()), 'address': N(s()), 'height_cm': N(i()), 'weight_kg': N(num()),
                                'occupation': N(s()), 'hobby': N(s()), 'emergency_contact': N(free), 'promo_opt_in': b()})
SC['PatientAddress'] = O({'id': uuid, 'label': s(), 'address': s(), 'lat': num(), 'lng': num(), 'landmark': N(s()), 'is_default': b(),
                          'in_service_area': b()}, ['label', 'address', 'lat', 'lng'])
SC['OnlinePaymentRequest'] = O({'method': e('qris', 'va', 'ewallet'), 'va_bank': N(s()), 'ewallet': N(s()), 'use_points': N(i())}, ['method'])
SC['OfflineBundle'] = O({'generated_at': dt, 'sessions': arr(R('Session')), 'patients': arr(R('PatientOverview')),
                         'templates': arr(R('Template')), 'body_areas': arr(R('BodyArea')), 'services': arr(R('Service'))}, ['generated_at'])
SC['WebhookAck'] = O({'ok': b()})

# ---------------------------------------------------------------- endpoints
# (method, path, tag, summary, roles, screens, phase, request, response, extra)
# response: 'X' → {data: X}; '[X]' → {data:[X], page}; None → 204
EP = []
def ep(m, p, tag, summ, roles, screens, phase, req=None, res=None, **x):
    EP.append(dict(m=m, p=p, tag=tag, summ=summ, roles=roles, screens=screens, phase=phase, req=req, res=res, **x))

T = 'Sistem & autentikasi'
ep('GET', '/v1/app/config', T, 'Versi minimum, status pemeliharaan, batas unggah', 'publik', 'UM-01, UM-02, UM-03', 0, res='AppConfig', auth=False)
ep('POST', '/v1/auth/staff/login', T, 'Login staf (username + password); kunci 5 menit setelah 5× gagal', 'publik', 'UM-04', 0, 'LoginRequest', 'TokenPair', auth=False, errors=['auth_invalid', 'account_locked', 'account_inactive'])
ep('POST', '/v1/auth/refresh', T, 'Tukar refresh token (rotasi)', 'staf, pasien', '—', 0, {'refresh_token': s()}, 'TokenPair', auth=False)
ep('POST', '/v1/auth/logout', T, 'Cabut refresh token perangkat ini', 'staf, pasien', 'UM-11', 0)
ep('POST', '/v1/auth/staff/first-login', T, 'Ganti password sementara (langkah 1 UM-05)', 'staf', 'UM-05', 0, 'FirstLogin', 'TokenPair')
ep('POST', '/v1/auth/staff/password', T, 'Ubah password; sesi di perangkat lain dicabut', 'staf', 'UM-12', 0, 'ChangePassword')
ep('POST', '/v1/auth/staff/forgot', T, 'Minta reset ke admin → approval password_reset; respons selalu sama', 'publik', 'UM-06', 0, {'username': s(), 'note': N(s())}, auth=False, status=202)
ep('POST', '/v1/auth/patient/otp', T, 'Kirim OTP WhatsApp (ulang ≥60 dtk, maks 5×/jam)', 'publik', 'PS-02, PS-20', 3, 'OtpRequest', auth=False, status=202, errors=['rate_limited'])
ep('POST', '/v1/auth/patient/verify', T, 'Verifikasi OTP → token + status penautan data', 'publik', 'PS-02', 3, 'OtpVerify', 'PatientAuthResult', auth=False)
ep('POST', '/v1/patient/link', T, 'Tautkan akun ke data pasien lama (konfirmasi tanggal lahir, maks 3×)', 'pasien', 'PS-03', 3, 'PatientLink', 'Patient')
ep('POST', '/v1/patient/register', T, 'Daftar pasien baru dari app', 'pasien', 'PS-03', 3, 'PatientInput', 'Patient', status=201)
ep('GET', '/v1/me', T, 'Profil staf, peran & cabang, izin efektif', 'staf', 'UM-08, UM-11', 0, res='Me')
ep('POST', '/v1/me/devices', T, 'Daftarkan token push FCM perangkat', 'staf, pasien', 'UM-05, PS-02', 0, 'DeviceRegistration')
ep('GET', '/v1/me/notification-settings', T, 'Pengaturan notifikasi', 'staf, pasien', 'UM-13, PS-17', 0, res='NotificationSettings')
ep('PUT', '/v1/me/notification-settings', T, 'Simpan pengaturan notifikasi (jenis terkunci diabaikan)', 'staf, pasien', 'UM-13, PS-17', 0, 'NotificationSettings', 'NotificationSettings')
ep('GET', '/v1/me/offline-bundle', T, 'Data hari ini untuk mode offline terapis', 'terapis', 'TR-01, TR-04', 1, res='OfflineBundle', params=['date'])

T = 'Notifikasi & pencarian'
ep('GET', '/v1/notifications', T, 'Daftar notifikasi (90 hari)', 'staf, pasien', 'UM-09, PS-17', 0, res='[Notification]', params=['unread_only', 'cursor', 'limit'])
ep('POST', '/v1/notifications/{id}/read', T, 'Tandai dibaca', 'staf, pasien', 'UM-09', 0)
ep('POST', '/v1/notifications/read-all', T, 'Tandai semua dibaca', 'staf, pasien', 'UM-09', 0)
ep('DELETE', '/v1/notifications/{id}', T, 'Hapus notifikasi (geser)', 'staf, pasien', 'UM-09', 0)
ep('GET', '/v1/search', T, 'Pencarian global: nama, #nomor, 4 digit HP (sesuai izin)', 'staf', 'UM-10', 0, res='SearchResult', params=['q'])

T = 'Pasien'
ep('GET', '/v1/patients', T, 'Daftar pasien + filter', 'terapis◐, kasir, owner', 'TR-06, KS-03, OW-03', 1, res='[PatientListItem]',
   params=['q', 'filter', 'branch_id', 'archived', 'cursor', 'limit'], note='filter: active_month | inactive_30d | package_low | has_package | unpaid. Terapis hanya pasien yang pernah/akan ditanganinya.')
ep('POST', '/v1/patients', T, 'Tambah pasien; cek ganda nama+tgl lahir / HP', 'kasir, owner', 'KS-04', 1, 'PatientInput', 'Patient', status=201, errors=['duplicate_patient'], idem=True)
ep('POST', '/v1/patients/duplicates/check', T, 'Cek kandidat data ganda sebelum simpan', 'kasir, owner', 'KS-04, KS-02, ST-08', 1, 'PatientInput', '[DuplicateCandidate]')
ep('GET', '/v1/patients/{id}', T, 'Data identitas pasien (kontak disamarkan sesuai peran)', 'terapis◐, kasir, owner', 'KS-05, TR-05', 1, res='Patient')
ep('PATCH', '/v1/patients/{id}', T, 'Ubah data pasien (If-Match: version)', 'kasir, owner', 'KS-04', 1, 'PatientInput', 'Patient', errors=['edit_conflict'])
ep('GET', '/v1/patients/{id}/overview', T, 'Ringkasan klinis: cedera, tren nyeri, paket, program, flag', 'terapis◐, kasir◐, owner', 'TR-05, KS-05', 1, res='PatientOverview')
ep('GET', '/v1/patients/{id}/sessions', T, 'Riwayat sesi pasien', 'terapis◐, kasir, owner', 'TR-05, KS-05', 1, res='[Session]', params=['cursor', 'limit'])
ep('GET', '/v1/patients/{id}/legacy-records', T, 'Catatan lama dari sistem Laravel (baca-saja)', 'terapis, owner', 'TR-05', 1, res='[LegacyRecord]')
ep('POST', '/v1/patients/{id}/archive', T, 'Arsipkan pasien (bukan hapus)', 'kasir, owner', 'KS-04', 1, {'reason': N(s())}, 'Patient')
ep('POST', '/v1/patients/{id}/restore', T, 'Pulihkan dari arsip', 'owner', 'OW-03', 1, res='Patient')
ep('POST', '/v1/patients/{id}/merge', T, 'Gabungkan pasien ganda ke {id}', 'owner', 'OW-03', 1, 'MergeRequest', 'Patient')
ep('GET', '/v1/patients/{id}/packages', T, 'Paket milik pasien', 'kasir, owner, terapis◐', 'KS-05, KS-10', 2, res='[PackageOwnership]')
ep('GET', '/v1/patients/{id}/points', T, 'Saldo & riwayat poin', 'kasir, owner', 'KS-05, KS-10', 3, res='PointsSummary')

T = 'Intake QR (WB-01)'
ep('GET', '/v1/public/intake/{branch_token}', T, 'Info cabang untuk form intake', 'publik', 'WB-01', 1, res={'branch_name': s(), 'policy_version': s(), 'policy_url': s()}, auth=False)
ep('POST', '/v1/public/intake/uploads', T, 'Signed URL unggah foto rontgen (maks 3)', 'publik', 'WB-01', 1, {'branch_token': s(), 'mime': s(), 'size_bytes': i()}, 'UploadTicket', auth=False, status=201)
ep('POST', '/v1/public/intake', T, 'Kirim form intake → nomor antrian', 'publik', 'WB-01, WB-01b', 1, 'IntakeSubmissionInput', 'IntakeReceipt', auth=False, status=201, errors=['rate_limited'])
ep('GET', '/v1/intake', T, 'Daftar intake masuk (polling 10 dtk / push)', 'kasir, owner', 'KS-02', 1, res='[IntakeSubmission]', params=['status'])
ep('POST', '/v1/intake/{id}/process', T, 'Buat pasien / tautkan ke pasien lama / tolak', 'kasir, owner', 'KS-02, ST-08', 1, 'IntakeProcess', {'patient': R('Patient'), 'session': N(R('Session'))}, errors=['duplicate_patient'])
ep('POST', '/v1/branches/{id}/intake-token/rotate', T, 'Ganti QR intake cabang', 'owner', 'KS-02', 1, res={'intake_url': s(), 'token': s()})

T = 'Jadwal & sesi'
ep('GET', '/v1/sessions', T, 'Daftar sesi per tanggal/terapis/status', 'terapis◐, kasir, owner', 'TR-01, KS-01, OW-02', 1, res='[Session]',
   params=['date', 'from', 'to', 'therapist_id', 'status', 'branch_id', 'cursor'], note='Terapis otomatis difilter ke sesinya sendiri.')
ep('POST', '/v1/sessions', T, 'Buat jadwal / sesi walk-in', 'kasir, owner', 'KS-06, KS-01', 1, 'SessionCreate', 'Session', status=201, errors=['slot_unavailable'], idem=True)
ep('GET', '/v1/sessions/{id}', T, 'Detail sesi', 'terapis◐, kasir, owner', 'TR-08, KS-01', 1, res='Session')
ep('PATCH', '/v1/sessions/{id}', T, 'Pindah jadwal / ganti terapis & ruang (jejak jadwal lama disimpan)', 'kasir, owner', 'KS-06, KS-01', 1, 'SessionUpdate', 'Session', errors=['slot_unavailable', 'edit_conflict'])
ep('POST', '/v1/sessions/{id}/transitions', T, 'Ubah status sesi sesuai §6.2', 'terapis◐, kasir, owner', 'TR-01, KS-01, TR-04', 1, 'SessionTransition', 'Session', errors=['invalid_transition'], idem=True,
   note='arrive: kasir. start/complete: terapis sesi itu (complete butuh rekam sesi lengkap → tagihan Draft terbentuk). no_show/cancel: alasan wajib.')
ep('POST', '/v1/sessions/{id}/reschedule-requests', T, 'Terapis minta pindah jadwal → notifikasi front desk', 'terapis', 'TR-01', 1, 'RescheduleRequest', status=201)
ep('POST', '/v1/sessions/bulk-reassign', T, 'Pindah sesi massal (terapis berhalangan)', 'kasir, owner', 'KS-08', 1, 'BulkReassign', '[Session]')
ep('GET', '/v1/slots', T, 'Slot tersedia (jam buka, durasi, terapis, ruang)', 'kasir, owner, pasien', 'KS-06, PS-08, PS-11', 1, res='[Slot]',
   params=['branch_id', 'service_id', 'date', 'therapist_id', 'location_type'])
ep('GET', '/v1/therapists/{id}/week', T, 'Jadwal minggu, blok, cuti', 'terapis◐, owner', 'TR-02, OW-02', 1, res='WeekSchedule', params=['week_start'])
ep('POST', '/v1/availability-blocks', T, 'Tandai jam tidak tersedia (sekali/berulang)', 'terapis', 'TR-02', 1, 'AvailabilityBlock', 'AvailabilityBlock', status=201, errors=['slot_unavailable'])
ep('DELETE', '/v1/availability-blocks/{id}', T, 'Hapus blok', 'terapis', 'TR-02', 1)
ep('POST', '/v1/leave-requests', T, 'Ajukan cuti → approval', 'terapis', 'TR-03', 1, 'LeaveRequest', 'LeaveRequest', status=201)
ep('POST', '/v1/leave-requests/{id}/cancel', T, 'Batalkan pengajuan cuti (selama pending)', 'terapis', 'TR-03', 1, res='LeaveRequest')

T = 'Booking'
ep('GET', '/v1/bookings', T, 'Booking masuk', 'kasir, owner', 'KS-07', 2, res='[Booking]', params=['status', 'branch_id'])
ep('POST', '/v1/bookings/{id}/accept', T, 'Terima booking → sesi dijadwalkan', 'kasir, owner', 'KS-07', 2, 'BookingDecision', 'Booking', errors=['slot_unavailable'])
ep('POST', '/v1/bookings/{id}/propose', T, 'Usulkan jam lain', 'kasir, owner', 'KS-07', 2, 'BookingDecision', 'Booking')
ep('POST', '/v1/bookings/{id}/reject', T, 'Tolak (alasan wajib; DP dikembalikan otomatis)', 'kasir, owner', 'KS-07', 2, 'BookingDecision', 'Booking')
ep('POST', '/v1/public/bookings', T, 'Booking dari website (WB-03)', 'publik', 'WB-03', 2, 'PublicBookingCreate', 'Booking', auth=False, status=201, errors=['rate_limited'])

T = 'Rekam sesi'
ep('GET', '/v1/sessions/{id}/record', T, 'Rekam sesi (prefill dari sesi lalu & intake bila belum ada)', 'terapis, owner👁, kasir👁ringkasan', 'TR-04, TR-08', 1, res='SessionRecord')
ep('PUT', '/v1/sessions/{id}/record', T, 'Simpan rekam sesi (upsert, If-Match: version; boleh dari antrean offline)', 'terapis', 'TR-04', 1, 'SessionRecordInput', 'SessionRecord',
   errors=['edit_conflict', 'validation'], idem=True, note='Edit oleh pembuat ≤24 jam; setelahnya 403 → pakai addendum. 409 edit_conflict mengembalikan versi server (EditConflict).')
ep('POST', '/v1/sessions/{id}/record/send-summary', T, 'Kirim ringkasan ke pasien (tanpa analisa)', 'terapis', 'TR-04', 1, status=202, errors=['wa_send_failed'])
ep('POST', '/v1/sessions/{id}/record/addenda', T, 'Tambah addendum setelah 24 jam', 'terapis', 'TR-08', 1, 'Addendum', 'Revision', status=201)
ep('GET', '/v1/sessions/{id}/record/revisions', T, 'Riwayat perubahan', 'terapis, owner', 'TR-08', 1, res='[Revision]')
ep('DELETE', '/v1/sessions/{id}/record', T, 'Hapus catatan (soft delete; pembuat/admin)', 'terapis, admin, owner', 'TR-08', 1)
ep('GET', '/v1/body-areas', T, 'Daftar kode area tubuh', 'staf, pasien', 'TR-04', 1, res='[BodyArea]')

T = 'Lampiran'
ep('POST', '/v1/uploads', T, 'Minta signed upload URL (Supabase Storage)', 'staf, pasien', 'TR-04, KS-10, TR-09', 1, 'UploadRequest', 'UploadTicket', status=201, errors=['validation'], idem=True)
ep('POST', '/v1/uploads/{id}/complete', T, 'Konfirmasi unggahan selesai', 'staf, pasien', 'TR-04', 1, res='Attachment', errors=['upload_failed'])
ep('GET', '/v1/attachments/{id}/url', T, 'Signed download URL (5 menit), dicatat di audit log', 'sesuai §7', 'TR-05, TR-08, KS-15', 1, res='SignedUrl')

T = 'Home visit'
ep('GET', '/v1/sessions/{id}/home-visit', T, 'Detail home visit', 'terapis◐, kasir, owner', 'TR-09', 1, res='HomeVisit')
ep('POST', '/v1/sessions/{id}/home-visit/check-in', T, 'Check-in GPS (radius cabang)', 'terapis', 'TR-09', 1, 'CheckIn', 'HomeVisit', errors=['checkin_out_of_range'], idem=True)
ep('POST', '/v1/sessions/{id}/home-visit/check-out', T, 'Check-out (wajib sebelum tagih)', 'terapis', 'TR-09', 1, 'CheckIn', 'HomeVisit', idem=True)
ep('PUT', '/v1/sessions/{id}/home-visit/checklist', T, 'Simpan checklist alat', 'terapis', 'TR-09', 1, {'checklist': arr(O({'item': s(), 'checked': b()}))}, 'HomeVisit')
ep('POST', '/v1/sessions/{id}/home-visit/cancel', T, 'Batalkan di lokasi (alasan wajib)', 'terapis', 'TR-09', 1, 'CancelOnSite', 'HomeVisit')

T = 'Tagihan & pembayaran'
ep('GET', '/v1/invoices', T, 'Daftar tagihan per segmen', 'kasir, owner, terapis◐', 'KS-09, KS-13', 2, res='[Invoice]',
   params=['status', 'date', 'branch_id', 'method', 'collected_by', 'q', 'cursor'])
ep('POST', '/v1/invoices', T, 'Buat tagihan jual paket / manual', 'kasir, owner', 'KS-12', 2, 'InvoiceCreate', 'Invoice', status=201, idem=True)
ep('GET', '/v1/invoices/{id}', T, 'Detail tagihan + pembayaran', 'kasir, owner, terapis◐', 'KS-09, TR-10', 2, res='Invoice')
ep('PATCH', '/v1/invoices/{id}', T, 'Ubah item/voucher/diskon/poin (Draft; diskon/poin juga saat Belum bayar)', 'kasir, owner', 'KS-09', 2, 'InvoiceUpdate', 'Invoice',
   errors=['discount_needs_approval', 'points_insufficient', 'validation', 'edit_conflict'])
ep('POST', '/v1/invoices/{id}/issue', T, 'Terbitkan: Draft → Belum bayar (item terkunci)', 'kasir, owner, terapis◐', 'KS-09, TR-10', 2, res='Invoice', errors=['invalid_transition'])
ep('POST', '/v1/invoices/{id}/cancel', T, 'Batalkan tagihan (alasan wajib)', 'kasir, owner', 'KS-09', 2, {'reason': s()}, 'Invoice', errors=['cash_closed'])
ep('POST', '/v1/invoices/{id}/payments', T, 'Bayar: tunai/QRIS/VA/transfer/paket/poin/link; gabungan dengan beberapa panggilan', 'kasir, owner, terapis◐', 'KS-10, TR-10', 2,
   'PaymentCreate', 'PaymentResult', status=201, idem=True,
   errors=['payment_double_guard', 'package_empty', 'points_insufficient', 'payment_failed', 'transfer_pending_verify'],
   note='Tunai & paket langsung succeeded. QRIS/VA/link → pending, status final hanya dari webhook. Idempotency-Key wajib.')
ep('GET', '/v1/payments/{id}', T, 'Status pembayaran (polling 5 dtk untuk QRIS)', 'kasir, owner, terapis◐, pasien◐', 'KS-10, PS-09', 2, res='PaymentResult')
ep('POST', '/v1/payments/{id}/cancel', T, 'Batalkan QR/VA yang menunggu (buat QR baru)', 'kasir, owner, terapis◐', 'KS-10', 2, res='Payment', errors=['qris_expired'])
ep('GET', '/v1/payments', T, 'Transfer manual menunggu verifikasi', 'kasir, owner', 'KS-15', 2, res='[Payment]', params=['status', 'method'])
ep('POST', '/v1/payments/{id}/verify', T, 'Setujui / tolak transfer manual (bukan pengunggah)', 'kasir, owner', 'KS-15', 2, 'VerifyDecision', 'PaymentResult', errors=['forbidden'])
ep('POST', '/v1/invoices/{id}/payment-link', T, 'Kirim link bayar ke WA pasien', 'kasir, owner, terapis◐', 'KS-10, KS-18, TR-10', 2, res='Payment', status=201, errors=['wa_send_failed'])
ep('GET', '/v1/receipts/{id}', T, 'Isi struk', 'kasir, owner, terapis◐, pasien◐', 'KS-11, PS-15', 2, res='Receipt')
ep('POST', '/v1/receipts/{id}/send', T, 'Kirim ulang struk ke WhatsApp', 'kasir, owner, terapis◐', 'KS-11, KS-13', 2, status=202, errors=['wa_send_failed'])
ep('GET', '/v1/receipts/{id}/pdf', T, 'Signed URL PDF struk', 'kasir, owner, pasien◐', 'KS-11, PS-15', 2, res='SignedUrl')
ep('POST', '/v1/invoices/{id}/refunds', T, 'Ajukan / proses refund (di atas batas → approval)', 'kasir◐, owner', 'KS-14', 2, 'RefundCreate', 'Refund', status=201,
   errors=['refund_not_supported', 'cash_closed'])
ep('GET', '/v1/refunds', T, 'Daftar refund', 'kasir, owner', 'KS-13, OW-04', 2, res='[Refund]', params=['status', 'from', 'to'])
ep('GET', '/v1/vouchers/validate', T, 'Cek voucher untuk tagihan', 'kasir, owner, pasien', 'KS-09, PS-08', 2, res={'valid': b(), 'discount': money(), 'reason': N(s())}, params=['code', 'invoice_id'])

T = 'Kas & piutang'
ep('GET', '/v1/me/cash', T, 'Kas dibawa terapis (per hari)', 'terapis', 'TR-11', 2, res='[CashCarried]')
ep('POST', '/v1/cash-handovers', T, 'Serahkan kas ke kasir', 'terapis', 'TR-11', 2, 'HandoverCreate', 'CashHandover', status=201)
ep('GET', '/v1/cash-handovers', T, 'Serah terima masuk', 'kasir, owner', 'KS-16', 2, res='[CashHandover]', params=['status', 'date'])
ep('POST', '/v1/cash-handovers/{id}/receive', T, 'Terima kas (selisih → catatan + notifikasi owner)', 'kasir', 'KS-16', 2, 'HandoverReceive', 'CashHandover')
ep('GET', '/v1/cash-closings/preview', T, 'Hitungan tutup kas hari ini', 'kasir, owner', 'KS-17', 2, res='CashClosingPreview', params=['date', 'branch_id'])
ep('POST', '/v1/cash-closings', T, 'Tutup kas (transaksi hari itu terkunci)', 'kasir', 'KS-17', 2, 'CashClosingCreate', 'CashClosing', status=201, errors=['cash_closed', 'validation'])
ep('GET', '/v1/receivables', T, 'Piutang (tagihan belum lunas)', 'kasir👁, owner', 'KS-18', 2, res='[Receivable]', params=['min_age_days', 'cursor'])
ep('POST', '/v1/receivables/remind', T, 'Kirim link bayar/pengingat terpilih', 'kasir, owner', 'KS-18', 2, 'RemindRequest', status=202)

T = 'Komisi'
ep('GET', '/v1/me/commissions', T, 'Komisi saya', 'terapis', 'TR-12', 2, res='CommissionSummary', params=['period'])
ep('GET', '/v1/commissions', T, 'Rekap komisi semua terapis', 'owner', 'OW-07', 2, res='[CommissionSummary]', params=['period', 'branch_id'])
ep('POST', '/v1/commissions/approve', T, 'Setujui komisi periode', 'owner', 'OW-07', 2, 'CommissionAction', '[CommissionSummary]')
ep('POST', '/v1/commissions/mark-paid', T, 'Tandai komisi dibayar', 'owner', 'OW-07', 2, 'CommissionAction', '[CommissionSummary]')

T = 'Program latihan'
ep('GET', '/v1/exercises', T, 'Pustaka latihan', 'terapis, owner', 'TR-13, OW-15', 3, res='[Exercise]', params=['q', 'body_area', 'status'])
ep('POST', '/v1/exercises', T, 'Tambah latihan (terapis → status proposed)', 'terapis, owner', 'OW-15', 3, 'Exercise', 'Exercise', status=201)
ep('PATCH', '/v1/exercises/{id}', T, 'Ubah latihan', 'owner', 'OW-15', 3, 'Exercise', 'Exercise')
ep('POST', '/v1/patients/{id}/exercise-programs', T, 'Kirim program latihan ke pasien (push + WA)', 'terapis', 'TR-13', 3, 'ExerciseProgramInput', 'ExerciseProgram', status=201)
ep('GET', '/v1/patients/{id}/exercise-programs', T, 'Program latihan pasien', 'terapis, owner', 'TR-05', 3, res='[ExerciseProgram]')

T = 'Owner: laporan & persetujuan'
ep('GET', '/v1/reports/summary', T, 'Ringkasan bisnis (cache 5 menit)', 'owner', 'OW-01', 2, res='ReportSummary', params=['from', 'to', 'branch_id'])
ep('GET', '/v1/reports/{report}', T, 'Sub-laporan (tabel + grafik)', 'owner', 'OW-04', 2, res='ReportTable', params=['from', 'to', 'branch_id', 'group_by'])
ep('POST', '/v1/exports', T, 'Buat ekspor PDF/Excel (dicatat di audit log)', 'owner', 'OW-05', 2, 'ExportRequest', 'Export', status=202)
ep('GET', '/v1/exports/{id}', T, 'Status ekspor + URL unduh', 'owner', 'OW-05', 2, res='Export')
ep('GET', '/v1/approvals', T, 'Daftar persetujuan', 'owner', 'OW-06', 1, res='[Approval]', params=['status', 'type'])
ep('POST', '/v1/approvals/{id}/decide', T, 'Setujui / tolak', 'owner', 'OW-06', 1, 'ApprovalDecision', 'ApprovalResult')
ep('GET', '/v1/audit-logs', T, 'Audit log (baca-saja)', 'owner', 'OW-18', 2, res='[AuditLog]', params=['actor_id', 'action', 'patient_id', 'from', 'to', 'cursor'])
ep('GET', '/v1/reconciliation', T, 'Rekonsiliasi gateway per hari', 'owner', 'OW-19', 2, res='[Settlement]', params=['date', 'status'])
ep('POST', '/v1/reconciliation/{id}/check', T, 'Tandai selisih sudah dicek', 'owner', 'OW-19', 2, {'note': s()}, 'Settlement')
ep('POST', '/v1/campaigns/preview', T, 'Pratinjau penerima pengingat massal', 'owner', 'OW-20', 2, 'CampaignInput', 'CampaignPreview')
ep('POST', '/v1/campaigns', T, 'Kirim pengingat massal (maks 1×/7 hari per pasien)', 'owner', 'OW-20', 2, 'CampaignInput', {'campaign_id': uuid, 'queued': i()}, status=202)

T = 'Owner: pengaturan'
for path, name, schema, scr, ph in [('/v1/staff', 'staf', 'StaffInput', 'OW-08', 1), ('/v1/services', 'layanan & harga', 'Service', 'OW-09', 2),
                                     ('/v1/packages', 'paket', 'Package', 'OW-10', 2), ('/v1/commission-rules', 'aturan komisi', 'CommissionRule', 'OW-11', 2),
                                     ('/v1/vouchers', 'voucher', 'Voucher', 'OW-12', 2), ('/v1/templates', 'template', 'Template', 'OW-14', 1),
                                     ('/v1/announcements', 'pengumuman', 'Announcement', 'OW-16', 2), ('/v1/branches', 'cabang & ruang', 'Branch', 'OW-17', 3)]:
    out = 'Staff' if schema == 'StaffInput' else schema
    readers = 'staf' if path in ('/v1/services', '/v1/packages', '/v1/templates', '/v1/branches') else 'owner'
    ep('GET', path, T, f'Daftar {name}', readers, scr, ph, res=f'[{out}]')
    ep('POST', path, T, f'Tambah {name}', 'owner', scr, ph, schema, 'StaffCreated' if out == 'Staff' else out, status=201)
    ep('PATCH', f'{path}/{{id}}', T, f'Ubah {name}', 'owner', scr, ph, schema, out)
ep('POST', '/v1/staff/{id}/deactivate', T, 'Nonaktifkan staf (owner terakhir ditolak)', 'owner', 'OW-08', 1, res='Staff', errors=['conflict'])
ep('POST', '/v1/staff/{id}/activate', T, 'Aktifkan staf', 'owner', 'OW-08', 1, res='Staff')
ep('POST', '/v1/staff/{id}/reset-password', T, 'Reset password → sementara (tampil sekali)', 'owner', 'OW-08', 1, res={'temporary_password': s()})
ep('POST', '/v1/staff/{id}/sign-out-all', T, 'Keluarkan dari semua perangkat', 'owner', 'OW-08', 1)
ep('GET', '/v1/settings/points', T, 'Aturan poin & referral', 'owner', 'OW-13', 3, res='PointsRules')
ep('PUT', '/v1/settings/points', T, 'Simpan aturan poin & referral', 'owner', 'OW-13', 3, 'PointsRules', 'PointsRules')

T = 'Aplikasi pasien'
ep('GET', '/v1/patient/home', T, 'Beranda pasien', 'pasien', 'PS-05', 3, res='PatientHome')
ep('GET', '/v1/patient/profile', T, 'Profil sendiri', 'pasien', 'PS-18', 3, res='Patient')
ep('PATCH', '/v1/patient/profile', T, 'Ubah profil (ganti HP butuh OTP)', 'pasien', 'PS-18', 3, 'PatientProfileUpdate', 'Patient')
ep('GET', '/v1/patient/consent', T, 'Status persetujuan & versi kebijakan', 'pasien', 'PS-04', 3, res='Consent')
ep('POST', '/v1/patient/consent', T, 'Setujui kebijakan', 'pasien', 'PS-04', 3, 'ConsentInput', 'Consent', status=201)
ep('GET', '/v1/patient/addresses', T, 'Alamat tersimpan', 'pasien', 'PS-19', 3, res='[PatientAddress]')
ep('POST', '/v1/patient/addresses', T, 'Tambah alamat', 'pasien', 'PS-19', 3, 'PatientAddress', 'PatientAddress', status=201)
ep('PATCH', '/v1/patient/addresses/{id}', T, 'Ubah alamat', 'pasien', 'PS-19', 3, 'PatientAddress', 'PatientAddress')
ep('DELETE', '/v1/patient/addresses/{id}', T, 'Hapus alamat', 'pasien', 'PS-19', 3)
ep('GET', '/v1/patient/catalog', T, 'Layanan & paket di cabang', 'pasien', 'PS-08, PS-14', 3, res={'services': arr(R('Service')), 'packages': arr(R('Package'))}, params=['branch_id'])
ep('GET', '/v1/patient/bookings', T, 'Jadwal saya (mendatang & lalu)', 'pasien', 'PS-10', 3, res='[Booking]', params=['scope'])
ep('POST', '/v1/patient/bookings', T, 'Booking (maks n aktif)', 'pasien', 'PS-08', 3, 'BookingCreate', {'booking': R('Booking'), 'dp_invoice': N(R('Invoice'))}, status=201, errors=['slot_unavailable', 'conflict'], idem=True)
ep('POST', '/v1/patient/bookings/{id}/reschedule', T, 'Ubah jadwal (sebelum batas waktu)', 'pasien', 'PS-11', 3, {'start': dt}, 'Booking', errors=['forbidden', 'slot_unavailable'])
ep('POST', '/v1/patient/bookings/{id}/cancel', T, 'Batalkan jadwal', 'pasien', 'PS-11', 3, {'reason': s()}, 'Booking')
ep('GET', '/v1/patient/sessions', T, 'Riwayat sesi versi pasien', 'pasien', 'PS-12', 3, res='[PatientSessionSummary]')
ep('GET', '/v1/patient/sessions/{id}', T, 'Detail sesi versi pasien (tanpa analisa)', 'pasien', 'PS-12', 3, res='PatientSessionSummary')
ep('GET', '/v1/patient/exercises', T, 'Program latihan aktif & lalu', 'pasien', 'PS-06, PS-07', 3, res='[ExerciseProgram]')
ep('POST', '/v1/patient/exercise-logs', T, 'Centang latihan / catatan untuk terapis', 'pasien', 'PS-06, PS-07', 3, 'ExerciseLogInput', status=201, idem=True)
ep('GET', '/v1/patient/invoices', T, 'Tagihan & riwayat pembayaran', 'pasien', 'PS-13', 3, res='[Invoice]', params=['status'])
ep('POST', '/v1/patient/invoices/{id}/pay', T, 'Bayar online (QRIS/VA/e-wallet) → URL gateway', 'pasien', 'PS-09', 3, 'OnlinePaymentRequest', 'PaymentResult', status=201,
   errors=['payment_double_guard', 'points_insufficient'], idem=True)
ep('GET', '/v1/patient/packages', T, 'Paket saya', 'pasien', 'PS-13', 3, res='[PackageOwnership]')
ep('POST', '/v1/patient/packages/purchase', T, 'Beli/perpanjang paket → tagihan', 'pasien', 'PS-14', 3, {'package_id': uuid}, 'Invoice', status=201, idem=True)
ep('GET', '/v1/patient/points', T, 'Poin & referral', 'pasien', 'PS-16', 3, res='PointsSummary')
ep('POST', '/v1/patient/account/deletion', T, 'Minta hapus akun (OTP)', 'pasien', 'PS-20', 3, {'otp_code': s()}, {'status': s(), 'requested_at': dt}, status=202)

T = 'Webhook & realtime'
ep('POST', '/v1/webhooks/payments/tripay', T, 'Callback Tripay (verifikasi X-Callback-Signature HMAC-SHA256; idempoten per reference)', 'gateway', '—', 2, free, 'WebhookAck', auth=False)
ep('POST', '/v1/webhooks/whatsapp', T, 'Status kirim pesan WhatsApp', 'gateway', '—', 2, free, 'WebhookAck', auth=False)
ep('GET', '/v1/events', T, 'Server-Sent Events: payment.updated, intake.new, session.updated (opsional; fallback polling)', 'staf, pasien', 'KS-02, KS-10, TR-01', 2,
   res=None, sse=True)

# ---------------------------------------------------------------- build OpenAPI
PARAM_DEF = {
    'cursor': s('Kursor dari page.next_cursor'), 'limit': i('1–100, default 20', minimum=1, maximum=100), 'q': s(), 'date': date, 'from': date, 'to': date,
    'status': s(), 'branch_id': uuid, 'therapist_id': uuid, 'service_id': uuid, 'location_type': e('clinic', 'home_visit'), 'week_start': date,
    'period': s('YYYY-MM'), 'unread_only': b(), 'filter': s(), 'archived': b(), 'type': s(), 'method': s(), 'collected_by': uuid, 'min_age_days': i(),
    'actor_id': uuid, 'action': s(), 'patient_id': uuid, 'group_by': e('day', 'week', 'month', 'branch', 'method', 'therapist'), 'scope': e('upcoming', 'past'),
    'body_area': s(), 'code': s(), 'invoice_id': uuid,
}

def schema_of(x):
    if x is None: return None
    if isinstance(x, dict):
        if any(k in x for k in ('type', '$ref', 'allOf', 'oneOf')): return x
        return O(x, [k for k, v in x.items() if not v.get('nullable')])   # peta properti ringkas
    if x.startswith('['):
        return O({'data': arr(R(x[1:-1])), 'page': R('PageInfo')}, ['data', 'page'])
    return R(x)

def wrap(x):
    if x is None: return None
    if isinstance(x, str) and x.startswith('['): return schema_of(x)
    return O({'data': schema_of(x)}, ['data'])

def op_id(m, p):
    parts = [w for w in re.split(r'[/{}-]', p.replace('/v1/', '')) if w]
    return m.lower() + ''.join(w.capitalize() for w in parts)

STD_ERR = {'400': 'validation', '401': 'auth_expired', '403': 'forbidden', '404': 'not_found', '409': 'conflict', '422': 'validation', '429': 'rate_limited', '500': 'server_error'}
CODE_STATUS = {'duplicate_patient': '409', 'edit_conflict': '409', 'invalid_transition': '409', 'slot_unavailable': '409', 'payment_double_guard': '409',
               'cash_closed': '409', 'conflict': '409', 'idempotency_mismatch': '409', 'auth_invalid': '401', 'account_locked': '423',
               'account_inactive': '403', 'checkin_out_of_range': '422', 'package_empty': '422', 'points_insufficient': '422',
               'discount_needs_approval': '202', 'transfer_pending_verify': '409', 'refund_not_supported': '422', 'payment_failed': '402',
               'qris_expired': '410', 'wa_send_failed': '502', 'upload_failed': '422', 'rate_limited': '429', 'validation': '422', 'forbidden': '403'}

paths = {}
for d in EP:
    op = {'tags': [d['tag']], 'summary': d['summ'], 'operationId': op_id(d['m'], d['p']),
          'description': f"**Peran:** {d['roles']} · **Layar:** {d['screens']} · **Fase:** {d['phase']}" + (f"\n\n{d['note']}" if d.get('note') else ''),
          'x-roles': d['roles'], 'x-screens': d['screens'], 'x-phase': d['phase']}
    params = [{'name': n, 'in': 'path', 'required': True, 'schema': ({'type': 'string'} if n in ('gateway', 'report', 'branch_token') else uuid)}
              for n in re.findall(r'{(\w+)}', d['p'])]
    for n in d.get('params', []):
        params.append({'name': n, 'in': 'query', 'required': n in ('q',) and d['p'] == '/v1/search', 'schema': PARAM_DEF.get(n, s())})
    if d.get('idem'):
        params.append({'$ref': '#/components/parameters/IdempotencyKey'})
    if d['m'] in ('PATCH', 'PUT') and d['req'] in ('PatientInput', 'SessionRecordInput', 'SessionUpdate', 'InvoiceUpdate', 'Service', 'Package'):
        params.append({'$ref': '#/components/parameters/IfMatch'})
    if d.get('auth', True) and not d['p'].startswith('/v1/patient') and d['roles'] not in ('pasien', 'publik', 'gateway'):
        params.append({'$ref': '#/components/parameters/BranchId'})
    if params: op['parameters'] = params
    if d['req'] is not None:
        op['requestBody'] = {'required': True, 'content': {'application/json': {'schema': schema_of(d['req'])}}}
    st = str(d.get('status', 204 if d['res'] is None and not d.get('sse') else 200))
    if d.get('sse'):
        op['responses'] = {'200': {'description': 'Aliran event (text/event-stream)', 'content': {'text/event-stream': {'schema': s()}}}}
    elif d['res'] is None:
        op['responses'] = {st: {'description': 'Berhasil tanpa isi' if st == '204' else 'Diterima'}}
    else:
        op['responses'] = {st: {'description': 'Berhasil', 'content': {'application/json': {'schema': wrap(d['res'])}}}}
    codes = {}
    for c in d.get('errors', []):
        codes.setdefault(CODE_STATUS.get(c, '409'), []).append(c)
    if d['req'] is not None: codes.setdefault('422', []).append('validation')
    if d.get('auth', True): codes.setdefault('401', []).append('auth_expired'); codes.setdefault('403', []).append('forbidden')
    if '{' in d['p']: codes.setdefault('404', []).append('not_found')
    for stc, cs in sorted(codes.items()):
        if stc == '202': continue
        cs = sorted(set(cs))
        schema = R('EditConflict') if 'edit_conflict' in cs else R('Error')
        op['responses'][stc] = {'description': 'Kode error: ' + ', '.join(f'`{c}`' for c in cs), 'content': {'application/json': {'schema': schema}}}
    if not d.get('auth', True):
        op['security'] = []
    paths.setdefault(d['p'], {})[d['m'].lower()] = op

tags = []
for d in EP:
    if d['tag'] not in [t['name'] for t in tags]: tags.append({'name': d['tag']})

doc = {
    'openapi': '3.0.3',
    'info': {'title': 'One Lotus API', 'version': '1.0.0-draft',
             'description': 'Kontrak FE ↔ BE untuk aplikasi staf (Flutter), aplikasi pasien, dan web intake. Backend Go, database Supabase (Postgres). '
                            'Lihat docs/backend-spec.md untuk konvensi (amplop respons, error, idempotensi, sinkron offline, state machine).'},
    'servers': [{'url': 'https://api.onelotus.id', 'description': 'Produksi (contoh)'}, {'url': 'https://staging-api.onelotus.id', 'description': 'Staging (contoh)'}],
    'security': [{'bearer': []}],
    'tags': tags,
    'paths': paths,
    'components': {
        'securitySchemes': {'bearer': {'type': 'http', 'scheme': 'bearer', 'bearerFormat': 'JWT'}},
        'parameters': {
            'IdempotencyKey': {'name': 'Idempotency-Key', 'in': 'header', 'required': False, 'schema': s(),
                               'description': 'UUID unik per aksi; wajib untuk pembayaran & antrean offline. Ulang dengan kunci sama → respons sama.'},
            'IfMatch': {'name': 'If-Match', 'in': 'header', 'required': False, 'schema': s(), 'description': 'Nilai `version` terakhir yang diketahui klien.'},
            'BranchId': {'name': 'X-Branch-Id', 'in': 'header', 'required': False, 'schema': uuid, 'description': 'Cabang aktif (UM-08). Default: cabang pertama akun.'},
        },
        'schemas': SC,
    },
}
out = ROOT / 'docs'
out.mkdir(exist_ok=True)

class NoAlias(yaml.SafeDumper):
    def ignore_aliases(self, data): return True
(out / 'openapi.yaml').write_text(yaml.dump(doc, Dumper=NoAlias, sort_keys=False, allow_unicode=True, width=140))

# ---------------------------------------------------------------- markdown catalog
lines = ['# Katalog endpoint One Lotus API', '',
         f'Dibuat otomatis dari `tools/gen_api.py` — {len(EP)} endpoint. Jangan edit manual; ubah generator lalu jalankan ulang.', '',
         'Legenda peran: ◐ = terbatas (data milik sendiri / sesuai §7), 👁 = baca saja. Semua respons sukses dibungkus `{"data": …}`; daftar menambah `page`.', '']
for t in tags:
    lines += [f"## {t['name']}", '', '| Metode | Path | Fungsi | Peran | Layar | Fase |', '|---|---|---|---|---|---|']
    for d in EP:
        if d['tag'] != t['name']: continue
        flag = ' 🔑' if d.get('idem') else ''
        lines.append(f"| `{d['m']}` | `{d['p']}`{flag} | {d['summ']} | {d['roles']} | {d['screens']} | {d['phase']} |")
    lines.append('')
lines += ['🔑 = mendukung/mewajibkan header `Idempotency-Key` (aman diulang dari antrean offline).', '']
(out / 'api-endpoints.md').write_text('\n'.join(lines))
print(len(EP), 'endpoints,', len(SC), 'schemas')
