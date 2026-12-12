import fs from 'node:fs';
import path from 'node:path';
import {createHash} from 'node:crypto';
import {fileURLToPath} from 'node:url';

// For reproducibility reports only. Never substitute a normalized digest for a
// final artifact hash, signature check, or transport integrity check.
export async function peBuildFingerprint(file) {
  const fd=fs.openSync(file,'r'),dos=Buffer.alloc(64),coff=Buffer.alloc(12);
  let stampOffset;
  try{
    if(fs.readSync(fd,dos,0,64,0)!==64 || dos.toString('ascii',0,2)!=='MZ')throw Error('Missing DOS header');
    const start=dos.readUInt32LE(60);
    if(fs.readSync(fd,coff,0,12,start)!==12||coff.readUInt32LE(0)!==0x4550)throw Error('Missing PE header');
    stampOffset=start+8;
  }finally{fs.closeSync(fd);}
  const raw=createHash('sha256'),normalized=createHash('sha256');
  let offset=0;
  for await(const chunk of fs.createReadStream(file)){
    raw.update(chunk);
    const begin=Math.max(0,stampOffset-offset),end=Math.min(chunk.length,stampOffset+4-offset);
    if(begin<end)chunk.fill(0,begin,end);
    normalized.update(chunk);offset+=chunk.length;
  }
  return {sha256:raw.digest('hex'),withoutCOFFTimestamp:normalized.digest('hex'),coffTimestamp:coff.readUInt32LE(8)};
}
export function compareUnsignedBuilds(a,b) {
  if(!a?.buildInstance||!b?.buildInstance||a.buildInstance===b.buildInstance)throw Error('Two different build instances are required');
  for(const key of ['sourceCommit','version','platform','arch','go','nsis','catalogPublicKeys','goSumSHA256','desktopSHA256'])if(!a[key]||a[key]!==b[key])throw Error('Independent builds differ: '+key);
  if(!a.unsigned||!b.unsigned||![a,b].every(x=>[x.unsigned.sha256,x.unsigned.withoutCOFFTimestamp,x.installerSHA256].every(h=>typeof h==='string'&&/^[a-f0-9]{64}$/.test(h))))throw Error('Invalid unsigned/final build fingerprint');
  const timestampOnly=a.unsigned.sha256!==b.unsigned.sha256&&a.unsigned.coffTimestamp!==b.unsigned.coffTimestamp;
  if(a.unsigned.withoutCOFFTimestamp!==b.unsigned.withoutCOFFTimestamp||(!timestampOnly&&a.unsigned.sha256!==b.unsigned.sha256))throw Error('Unexplained unsigned installer differences: investigate; publication is blocked');
  return {timestampOnly,finalBytesEqual:a.installerSHA256===b.installerSHA256,finalizationChangedA:a.installerSHA256!==a.unsigned.sha256,finalizationChangedB:b.installerSHA256!==b.unsigned.sha256};
}
if(process.argv[1]&&path.resolve(process.argv[1])===fileURLToPath(import.meta.url)){
 try{
   const [mode,...args]=process.argv.slice(2);
   if(mode==='fingerprint'&&args.length===1)console.log(JSON.stringify(await peBuildFingerprint(args[0])));
   else if(mode==='compare'&&args.length===2)console.log(JSON.stringify(compareUnsignedBuilds(...args.map(f=>JSON.parse(fs.readFileSync(f,'utf8')))),null,2));
   else throw Error('Usage: fingerprint <unsigned-pe> | compare <build-manifest1> <build-manifest2>');
 }catch(e){console.error(e.message);process.exitCode=1;}
}
