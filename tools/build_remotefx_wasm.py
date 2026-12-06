"""Build scalar and SIMD128 implementations of the same per-tile RemoteFX ABI.

Modules are freestanding, import-free and fixed at 2 MiB. --check verifies
source and binary manifests offline. No batched entropy module is shipped.
"""
import argparse
import hashlib
import json
import os
from pathlib import Path
import shutil
import subprocess

ROOT=Path(__file__).resolve().parent.parent
SOURCES=(ROOT/'internal/rdp/wasm/remotefx.c',ROOT/'internal/rdp/source_remotefx_entropy.h')
OUTPUTS=((ROOT/'internal/wsmedia/web/remotefx.wasm',False),(ROOT/'internal/wsmedia/web/remotefx-simd.wasm',True))
def sha(p):return hashlib.sha256(p.read_bytes()).hexdigest()
def source_sha(p):return hashlib.sha256(p.read_bytes().replace(b'\r\n',b'\n')).hexdigest()
def source_hashes():return {p.relative_to(ROOT).as_posix():source_sha(p) for p in SOURCES}
def verify():
    for output,simd in OUTPUTS:
        metadata=json.loads(output.with_suffix('.wasm.json').read_text())
        if metadata['sources']!=source_hashes() or metadata['sha256']!=sha(output) or metadata.get('simd128',False)!=simd:raise ValueError('RemoteFX WASM is stale; rebuild with tools/build_remotefx_wasm.py')
def main():
    parser=argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--cc',default=os.environ.get('WASI_CC',''))
    parser.add_argument('--check',action='store_true')
    options=parser.parse_args()
    if options.check:
        verify();print('Per-tile scalar/SIMD WASM source and binary hashes match');return
    cc=options.cc or shutil.which('clang')
    if not cc:raise SystemExit('Set WASI_CC or --cc to WASI SDK clang')
    compiler=subprocess.check_output([str(cc),'--version'],text=True).splitlines()[0]
    for output,simd in OUTPUTS:
        command=[str(cc),'--target=wasm32-unknown-unknown','-O3','-ffreestanding','-fno-builtin','-nostdlib',str(SOURCES[0]),'-Wl,--no-entry','-Wl,--export-memory','-Wl,--initial-memory=2097152','-Wl,--max-memory=2097152','-Wl,-z,stack-size=65536']
        if simd:command+=['-msimd128','-DFX_WASM_SIMD=1','-fno-vectorize','-fno-slp-vectorize']
        for name in ('fx_input','fx_output','fx_shifts','fx_tile'):command.append('-Wl,--export='+name)
        subprocess.run(command+['-o',str(output)],check=True,cwd=ROOT)
        output.with_suffix('.wasm.json').write_text(json.dumps({'sources':source_hashes(),'sha256':sha(output),'compiler':compiler,'simd128':simd,'memory_bytes':2097152,'abi':'single-tile'},indent=2)+'\n')
        print(f'Built {output.relative_to(ROOT)} ({output.stat().st_size} bytes)')
if __name__=='__main__':main()
