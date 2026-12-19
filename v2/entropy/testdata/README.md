# Independent entropy reference streams

Generated with Kanzi Java commit `1bc1335f` using the checked-in
`GenerateEntropyReference.java` for legacy v6/v7 fixtures. The v8 fixtures
(`tpaq-v8.bin` and `tpaqx-v8.bin`) were regenerated from the synced v8 Java
`TPAQEncoder` and verified byte-for-byte identical against C++ and Go.

The six `.bin` files contain raw entropy payloads (not complete `.knz` files).
They cover TPAQ and TPAQX with explicit `bsVersion` 6, 7 and 8,
`blockSize=32768`, and `size=12291`. `reference-input.bin` is the expected plaintext.
The input alternates structured, high-bit random and small-alphabet regions.
Its non-power-of-two size also exercises version-dependent predictor allocation.

Regenerate from this directory, using a build of the recorded Java revision:

```sh
javac --release 11 -cp "$KANZI_JAVA_CLASSES" GenerateEntropyReference.java
java -cp ".:$KANZI_JAVA_CLASSES" GenerateEntropyReference
```

The Java runtime is needed only to regenerate fixtures; Go tests read the saved files.
v6/v7 TPAQ streams may coincide; TPAQX v6 differs from v7/v8, and v8 includes
the 1-bit byte-bypass flag plus the v8 model updates.
Legacy v6 fixtures deliberately use Java because historical Java/Go TPAQ behavior
differs from C++ in that version. These are reference encodings produced now with
explicit legacy contexts, not archived files from a historical release.

SHA-256:

- `reference-input.bin`: `42dbb76071396955aa1c615a75a17208548c89f882f80d9122168f0995fb1e23`
- `tpaq-v6.bin`: `5f5461a5695475848c76a47d91d0900c56cd06f0d9614860d217258feb0779c2`
- `tpaq-v7.bin`: `88848e7840e0a98acf6d333056db3020e89f160d0ac79bcdaac6ed9edaa40cce`
- `tpaq-v8.bin`: `8008d40842bbed9333ec94dab36b11859ae003677cc94ed50349aeded3f3f38f`
- `tpaqx-v6.bin`: `6f3e3d27890d3be9c376e3dbc8962af4c3256bbc6c1c66178a10bf3e045a2d3f`
- `tpaqx-v7.bin`: `4e50cda3ddb0e73fef360db3fd3b644287fe7c769ea5fcc13708f08ea988a2c0`
- `tpaqx-v8.bin`: `c6b03ffd121cb03fb176168d49e3ee15e22890fd5b7329164cf8a930853bf990`
