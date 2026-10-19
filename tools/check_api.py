import sys, yaml, json, re, jsonschema
spec = yaml.safe_load(open('docs/openapi.yaml'))
meta = yaml.safe_load(open(sys.argv[1]))
v = jsonschema.Draft4Validator(meta)
errs = sorted(v.iter_errors(json.loads(json.dumps(spec, default=str))), key=lambda e: list(e.path))
for e in errs[:15]: print('SCHEMA', list(e.path)[:6], e.message[:160])
# refs resolve
def walk(o):
    if isinstance(o, dict):
        for k, val in o.items():
            if k == '$ref': yield val
            else: yield from walk(val)
    elif isinstance(o, list):
        for x in o: yield from walk(x)
missing = {r for r in walk(spec) if r.split('/')[-1] not in spec['components'][r.split('/')[2]]}
print('missing refs', missing)
ops = [op['operationId'] for p in spec['paths'].values() for op in p.values()]
dups = {o for o in ops if ops.count(o) > 1}
print('dup operationIds', dups)
for p, item in spec['paths'].items():
    for m, op in item.items():
        names = {x.get('name') for x in op.get('parameters', []) if x.get('in') == 'path'}
        need = set(re.findall(r'{(\w+)}', p))
        if names != need: print('path param mismatch', m, p, names, need)
print('errors', len(errs), 'ops', len(ops))
