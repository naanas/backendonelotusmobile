"""Ubah dump phpMyAdmin (MySQL/MariaDB) menjadi SQL Postgres di schema `legacy`.

Pemakaian:
    python3 tools/load_mysql_dump.py u1581527_lotusdb.sql | psql "$DATABASE_URL" -v ON_ERROR_STOP=1

Hanya struktur kolom & data yang dibawa (tanpa index/trigger MySQL). Tipe dipetakan:
int/bigint → bigint, date → date, timestamp/datetime → timestamp, lainnya → text.
"""
import re, sys

TYPES = [(r'^(tiny|small|medium|big)?int', 'bigint'), (r'^date$', 'date'), (r'^(timestamp|datetime)', 'timestamp'),
         (r'^(decimal|double|float)', 'numeric')]

def pgtype(t):
    t = t.lower()
    for pat, pg in TYPES:
        if re.match(pat, t): return pg
    return 'text'

def parse_tables(txt):
    tables = {}
    for m in re.finditer(r"CREATE TABLE `(\w+)` \((.*?)\n\)", txt, re.S):
        cols = []
        for line in m.group(2).splitlines():
            cm = re.match(r"\s*`(\w+)` (\w+)", line)
            if cm: cols.append((cm.group(1), pgtype(cm.group(2))))
        tables[m.group(1)] = cols
    return tables

def parse_inserts(txt):
    out = {}
    for m in re.finditer(r"INSERT INTO `(\w+)` \(([^)]*)\) VALUES\s*", txt):
        t = m.group(1); cols = [c.strip().strip('`') for c in m.group(2).split(',')]
        i, rows = m.end(), []
        while True:
            while txt[i] in ' \n\r\t,': i += 1
            if txt[i] == ';': break
            i += 1; row = []
            while True:
                while txt[i] in ' \n\r\t': i += 1
                if txt[i] == "'":
                    i += 1; buf = []
                    while True:
                        c = txt[i]
                        if c == '\\':
                            nx = txt[i + 1]; buf.append({'n': '\n', 'r': '\r', 't': '\t', '0': ''}.get(nx, nx)); i += 2
                        elif c == "'" and txt[i + 1] == "'": buf.append("'"); i += 2
                        elif c == "'": i += 1; break
                        else: buf.append(c); i += 1
                    row.append(''.join(buf))
                else:
                    j = i
                    while txt[j] not in ',)': j += 1
                    tok = txt[i:j].strip(); i = j
                    row.append(None if tok.upper() == 'NULL' else tok)
                while txt[i] in ' \n\r\t': i += 1
                if txt[i] == ',': i += 1; continue
                if txt[i] == ')': i += 1; break
            rows.append(row)
        out.setdefault(t, [cols, []])[1].extend(rows)
    return out

def esc(v, typ):
    if v is None: return r'\N'
    if typ in ('date', 'timestamp') and str(v).startswith('0000-00-00'): return r'\N'
    return str(v).replace('\\', '\\\\').replace('\t', '\\t').replace('\n', '\\n').replace('\r', '\\r')

def main(path):
    txt = open(path, encoding='utf-8', errors='replace').read()
    tables, data = parse_tables(txt), parse_inserts(txt)
    w = sys.stdout.write
    w('begin;\ndrop schema if exists legacy cascade;\ncreate schema legacy;\n')
    for t, cols in tables.items():
        w(f'create table legacy.{t} (' + ', '.join(f'"{c}" {ty}' for c, ty in cols) + ');\n')
    for t, (cols, rows) in data.items():
        types = dict(tables[t])
        w(f'copy legacy.{t} (' + ', '.join(f'"{c}"' for c in cols) + ') from stdin;\n')
        for r in rows:
            w('\t'.join(esc(v, types[c]) for c, v in zip(cols, r)) + '\n')
        w('\\.\n')
    w('commit;\n')
    sys.stderr.write(' '.join(f'{t}={len(r)}' for t, (_, r) in data.items()) + '\n')

if __name__ == '__main__':
    main(sys.argv[1])
