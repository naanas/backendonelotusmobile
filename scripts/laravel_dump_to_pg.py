"""Ubah dump MySQL Laravel lama (phpMyAdmin) menjadi SQL Postgres untuk db/schema.sql.

Pemakaian:
    python scripts/laravel_dump_to_pg.py <dump.sql> <keluaran.sql>

Yang diimpor: roles, users, model_has_roles, data_pasiens, perawatan, forms (tabel milik framework dilewati).
Hasilnya berisi data pasien & hash password — jangan di-commit.
"""
import re
import sys

TABLES = ["roles", "users", "model_has_roles", "data_pasiens", "perawatan", "forms"]
SEQ_TABLES = ["users", "roles", "data_pasiens", "perawatan", "forms"]

# Literal string MySQL: '...' dengan escape backslash (\' \\ \n \r \").
STR = re.compile(r"'(?:[^'\\]|\\.)*'", re.S)
INSERT = re.compile(r"INSERT INTO `(\w+)` \(([^)]*)\) VALUES\s*((?:'(?:[^'\\]|\\.)*'|[^;'])*);", re.S)

# Dump MyISAM tidak punya foreign key: baris yatim (pemeriksaan tanpa pasien, peran milik user terhapus) dibuang.
PARENT = {
    "model_has_roles": "EXISTS (SELECT 1 FROM users u WHERE u.id = x.model_id)"
    " AND EXISTS (SELECT 1 FROM roles r WHERE r.id = x.role_id)",
    "perawatan": "EXISTS (SELECT 1 FROM data_pasiens p WHERE p.id = x.data_pasien_id)",
    "forms": "x.data_pasien_id IS NULL OR EXISTS (SELECT 1 FROM data_pasiens p WHERE p.id = x.data_pasien_id)",
}


def to_pg(values: str) -> str:
    """Prefiks E pada literal string agar escape backslash MySQL dibaca sama oleh Postgres."""
    values = re.sub(r"'0000-00-00(?: 00:00:00)?'", "NULL", values)  # tanggal nol MySQL
    return STR.sub(lambda m: "E" + m.group(0), values)


def main() -> None:
    src, dst = sys.argv[1], sys.argv[2]
    dump = open(src, encoding="utf-8").read()

    by_table: dict[str, list[str]] = {t: [] for t in TABLES}
    for m in INSERT.finditer(dump):
        table, cols, values = m.group(1), m.group(2).replace("`", ""), m.group(3)
        if table in by_table:
            by_table[table].append("(" + cols + ") VALUES\n" + to_pg(values) + ";")

    out = ["-- Dibuat oleh scripts/laravel_dump_to_pg.py", "BEGIN;"]
    out.append("DELETE FROM forms; DELETE FROM perawatan; DELETE FROM data_pasiens;")
    out.append("DELETE FROM model_has_roles; DELETE FROM personal_access_tokens; DELETE FROM users; DELETE FROM roles;")
    for t in TABLES:
        if t in PARENT:
            out.append(f"CREATE TEMP TABLE tmp_{t} (LIKE {t}) ON COMMIT DROP;")
            out += [f"INSERT INTO tmp_{t} {ins}" for ins in by_table[t]]
            out.append(f"INSERT INTO {t} SELECT * FROM tmp_{t} x WHERE {PARENT[t]};")
        else:
            out += [f"INSERT INTO {t} {ins}" for ins in by_table[t]]
    for t in SEQ_TABLES:
        out.append(f"SELECT setval('{t}_id_seq', GREATEST((SELECT coalesce(max(id), 0) FROM {t}), 1));")
    out.append("COMMIT;")
    open(dst, "w", encoding="utf-8", newline="\n").write("\n".join(out) + "\n")
    print("ditulis:", dst, {t: len(v) for t, v in by_table.items()}, "(jumlah blok INSERT)")


if __name__ == "__main__":
    main()
