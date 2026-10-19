#!/usr/bin/env python3
"""Ringkas kontrak endpoint dari docs/openapi.yaml: python3 tools/opsummary.py <path-prefix|operationId>..."""
import sys, yaml
spec = yaml.safe_load(open('docs/openapi.yaml'))
S = spec['components']['schemas']
def ref(x):
    if not isinstance(x, dict): return str(x)
    if '$ref' in x: return x['$ref'].split('/')[-1]
    if x.get('type') == 'array': return '[' + ref(x.get('items', {})) + ']'
    if x.get('type') == 'object' and 'properties' in x:
        return '{' + ', '.join(f"{k}{'*' if k in x.get('required', []) else ''}:{ref(v)}" for k, v in x['properties'].items()) + '}'
    if 'enum' in x: return '|'.join(map(str, x['enum']))
    return x.get('type', '?')
for path, ops in spec['paths'].items():
    for m, op in ops.items():
        if not isinstance(op, dict): continue
        if not any(path.startswith(a) or op.get('operationId') == a for a in sys.argv[1:]): continue
        params = []
        for p in op.get('parameters', []):
            if '$ref' in p: p = spec['components']['parameters'][p['$ref'].split('/')[-1]]
            params.append(f"{p['in'][0]}:{p['name']}{'*' if p.get('required') else ''}={ref(p.get('schema', {}))}")
        body = op.get('requestBody', {}).get('content', {}).get('application/json', {}).get('schema')
        oks = {c: ref(r.get('content', {}).get('application/json', {}).get('schema', {})) for c, r in op['responses'].items() if c.startswith('2')}
        print(f"{m.upper()} {path} [{op['operationId']}] {op.get('description','').split('·')[0].replace('**Peran:**','').strip()}")
        if params: print("   params:", ' '.join(params))
        if body: print("   body:", ref(body))
        print("   ok:", oks)
