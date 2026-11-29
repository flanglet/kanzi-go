#!/usr/bin/env python3
"""Generate RLT golden encodings with the independent C++ implementation."""
import argparse
import json
from pathlib import Path
import subprocess
import tempfile

parser = argparse.ArgumentParser(description=__doc__)
parser.add_argument("--cpp-root", type=Path, required=True, help="path to the kanzi-cpp checkout")
parser.add_argument("--output", type=Path, default=Path(__file__).with_name("rlt-reference.json"), help="destination fixture JSON")
args = parser.parse_args()
cases = []

def add(name, entropy, segments):
    cases.append(dict(name=name, entropy=entropy, segments=segments))

def literal(data):
    return dict(hex=bytes(data).hex())

def run(value, count):
    return dict(value=value, count=count)

# Both escape paths, with short runs in the main scan and in the final tail.
for entropy in ["", "NONE", "ANS0", "HUFFMAN", "RANGE", "TPAQ", "TPAQX", "tpaq", "tpaqX"]:
    for length in [3, 4, 5, 6]:
        add(f"policy/{entropy or 'default'}/run{length}", entropy,
            [run(7, length), literal(range(20, 40)), run(9, 128), run(11, length)])
for length in [3, 4, 5, 6, 7, 8, 9]:
    for entropy in ["NONE", "TPAQ"]:
        add(f"present-escape/{entropy}/tail{length}", entropy,
            [literal(range(256)), run(7, 128), run(0, length)])
# Keep zero the least frequent symbol while exercising an initial escape literal
# and trailing escaped runs. Every other byte occurs at least eight times.
for length in [3, 4, 5, 6]:
    for entropy in ["NONE", "TPAQ"]:
        add(f"escaped-run/{entropy}/tail{length}", entropy,
            [literal([0]), literal(bytes(range(1, 256))*8), run(7,128), run(0,length)])
# One-, two- and three-byte run-length encodings, and MAX_RUN splitting.
max_run = 0xFFFF + ((255-224) << 8) + 3 - 1
for length in [226, 227, 228, 7937, 7938, 7939, max_run-1, max_run, max_run+1, 2*max_run+5]:
    for present in [False, True]:
        add(f"run-length/{length}/escape-{present}", "NONE",
            ([literal(range(256))] if present else []) + [run(0, length)])
# Near the minimum-savings boundary; absent escape ensures no literal escaping.
for size in [1023, 1024, 1025, 2048, 4096]:
    for length in [4, 5, 6, 7, 8, 9]:
        tail = bytes(1 + (i % 254) for i in range(size-length))
        add(f"savings/{size}/run{length}", "NONE", [run(255,length), literal(tail)])
for size in [16, 17, 23, 24, 25, 31, 32]:
    add(f"scan-boundary/{size}", "NONE", [run(7,size)])

harness = r'''
#include "transform/RLT.hpp"
#include <fstream>
#include <vector>
#include <iostream>
int main(int argc, char** argv) {
    std::ifstream f(argv[2], std::ios::binary);
    std::vector<kanzi::byte> src((std::istreambuf_iterator<char>(f)), std::istreambuf_iterator<char>());
    kanzi::Context ctx;
    ctx.putString("entropy", argv[1]);
    kanzi::RLT r(ctx);
    std::vector<kanzi::byte> dst(r.getMaxEncodedLength(int(src.size())));
    kanzi::SliceArray<kanzi::byte> a(&src[0], int(src.size()), 0), b(&dst[0], int(dst.size()), 0);
    bool accepted = r.forward(a,b,int(src.size()));
    std::cout << accepted << " " << a._index << " " << b._index << " ";
    for (int i=0; i<b._index; i++)
        std::cout << "0123456789abcdef"[(unsigned char)dst[i] >> 4] << "0123456789abcdef"[(unsigned char)dst[i] & 15];
    std::cout << "\n";
}
'''
with tempfile.TemporaryDirectory(prefix="rlt-reference-") as tmp:
    tmp = Path(tmp)
    (tmp/"reference.cpp").write_text(harness)
    src = args.cpp_root/"src"
    subprocess.run(["g++", "-std=c++98", "-O2", "-I"+str(src), str(tmp/"reference.cpp"), str(src/"transform/RLT.cpp"), str(src/"Global.cpp"), "-o", str(tmp/"reference")], check=True)
    for case in cases:
        data = b"".join(bytes.fromhex(s["hex"]) if "hex" in s else bytes([s["value"]])*s["count"] for s in case["segments"])
        (tmp/"input").write_bytes(data)
        accepted, read, written, encoded = subprocess.check_output([str(tmp/"reference"),case["entropy"],str(tmp/"input")], text=True).split()
        case.update(accepted=accepted=="1", read=int(read), written=int(written), encoded=encoded)
args.output.write_text(json.dumps(cases, indent=2)+"\n")
