# RLT reference encodings

`rlt-reference.json` was generated with `generate_rlt_reference.py` from the
v8 C++ `RLT` implementation (2-byte `[escape, minRun]` header, `minRun = 4` by
default, and `minRun = 5` for `TPAQ`/`TPAQX` except on non-skewed binary blocks
with `binBytes >= 12.5%` and `maxFreq < 50%`).
The fixtures record input segments, entropy context, acceptance, consumed and
written counts, and exact output bytes, including rejected encodings near the
minimum-savings boundary.

Regenerate from a C++ checkout with that RLT policy:

```sh
python3 generate_rlt_reference.py --cpp-root /path/to/kanzi-cpp
```

Use `--output other-reference.json` to select a different filename in this
`testdata` directory. Directory components and symlink outputs are rejected.
Writes replace the destination atomically, leaving the old fixture intact if
generation fails.

Use `--help` for options. Regeneration requires g++; running Go tests does not.
The default entropy fixtures also test Go's no-context constructor.
