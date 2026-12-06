"""Build/verify the import-free Progressive state and entropy module."""
import argparse
import hashlib
import json
import os
from pathlib import Path
import shutil
import subprocess

ROOT=Path(__file__).resolve().parent.parent
SOURCES=tuple(ROOT/p for p in ('internal/rdp/wasm/progressive.c','internal/rdp/source_progressive_kernel.h','internal/rdp/source_remotefx_entropy.h'))
OUTPUT=ROOT/'internal/wsmedia/web/progressive.wasm'
def sha(p):return hashlib.sha256(p.read_bytes()).hexdigest()
def source_sha(p):return hashlib.sha256(p.read_bytes().replace(b'\r\n',b'\n')).hexdigest()
def verify():
    m=json.loads(OUTPUT.with_suffix('.wasm.json').read_text())
    if m['sources']!={p.relative_to(ROOT).as_posix():source_sha(p) for p in SOURCES} or m['sha256']!=sha(OUTPUT):raise ValueError('Progressive WASM is stale; rebuild tools/build_progressive_wasm.py')
def main():
    parser=argparse.ArgumentParser(description=__doc__);parser.add_argument('--cc',default=os.environ.get('WASI_CC',''));parser.add_argument('--check',action='store_true');args=parser.parse_args()
    if args.check:verify();print('Progressive WASM source and binary hashes match');return
    cc=args.cc or shutil.which('clang')
    if not cc:raise SystemExit('Set WASI_CC or --cc to WASI SDK clang')
    command=[str(cc),'--target=wasm32-unknown-unknown','-O3','-ffreestanding','-fno-builtin','-nostdlib',str(SOURCES[0]),'-Wl,--no-entry','-Wl,--export-memory','-Wl,--initial-memory=2097152','-Wl,--max-memory=134217728','-Wl,-z,stack-size=65536']
    for name in ('pg_input','pg_output','pg_alloc','pg_zero','pg_reset','pg_decode_tile','pg_pack_ref','pg_pack_ref16'):command.append('-Wl,--export='+name)
    subprocess.run(command+['-o',str(OUTPUT)],check=True,cwd=ROOT)
    OUTPUT.with_suffix('.wasm.json').write_text(json.dumps({'sources':{p.relative_to(ROOT).as_posix():source_sha(p) for p in SOURCES},'sha256':sha(OUTPUT),'abi':'progressive-tile-v1','max_memory_bytes':134217728},indent=2)+'\n')
    print(f'Built {OUTPUT.relative_to(ROOT)} ({OUTPUT.stat().st_size} bytes)')
if __name__=='__main__':main()
