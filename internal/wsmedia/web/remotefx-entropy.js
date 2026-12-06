// One per-tile ABI and upload path. SIMD falls back to scalar on unsupported
// engines or module failures. No entropy batching or deferred bulk upload.
export async function loadEntropy(mode='auto') {
  if(mode==='legacy')mode='scalar';
  if(!['auto','scalar','simd'].includes(mode))throw Error('Unknown RemoteFX entropy decoder');
  let failure;
  for(const kind of (mode==='auto'?['simd','scalar']:[mode])){try{
    const name=kind==='simd'?'remotefx-simd.wasm':'remotefx.wasm';
    const response=await fetch(new URL(name,import.meta.url));if(!response.ok)throw Error('RemoteFX WASM unavailable');
    const bytes=await response.arrayBuffer();if(bytes.byteLength>128*1024||!WebAssembly.validate(bytes))throw Error('RemoteFX WASM unsupported');
    const {instance}=await WebAssembly.instantiate(bytes,{}),e=instance.exports;
    if(!e.memory||!e.fx_input||!e.fx_output||!e.fx_shifts||!e.fx_tile||e.fx_tiles||e.memory.buffer.byteLength!==2*1024*1024)throw Error('Invalid per-tile RemoteFX WASM ABI');
    return {exports:e,kind};
  }catch(error){failure=error;}}
  throw failure;
}
