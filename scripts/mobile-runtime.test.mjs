import test from 'node:test';
import assert from 'node:assert/strict';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import crypto from 'node:crypto';
import {stage, verify, prepare, required, shellFiles} from './mobile-runtime.mjs';

test('one isolated staging fixture: complete inventory, repeat build, missing resources fail closed',()=>{
  const tmp=fs.mkdtempSync(path.join(os.tmpdir(),'mobile-staging-'));
  const work=path.join(tmp,'work'), harness=path.join(tmp,'harness'), node=path.join(tmp,'node'), dest=path.join(tmp,'out');
  const nodeRel=process.platform==='win32'?'node.exe':'bin/node';
  const put=(p,value='fixture, never executable')=>{fs.mkdirSync(path.dirname(p),{recursive:true});fs.writeFileSync(p,value);};
  try {
    for(const f of required) {
      if(f==='node/node.exe') put(path.join(node,nodeRel));
      else if(f.startsWith('node/')) put(path.join(node,f.slice(5)));
      else if(f.startsWith('vendor/deepseek-harness/')) put(path.join(harness,f.slice('vendor/deepseek-harness/'.length)));
      else put(path.join(work,f));
    }
    fs.mkdirSync(path.join(harness,'packages'),{recursive:true});
    put(path.join(work,'source-provenance.json'),'{}');
    put(path.join(work,'node-build.json'),JSON.stringify({platform:process.platform,arch:process.arch,nodeSHA256:crypto.createHash('sha256').update(fs.readFileSync(path.join(node,nodeRel))).digest('hex')}));
    put(path.join(work,'vendor/chisacode-remote/node_modules/node-pty/prebuilds/win32-x64/conpty.node'));
    stage(work,harness,node,dest); verify(dest);
    stage(work,harness,node,dest); verify(dest);
    const m=JSON.parse(fs.readFileSync(path.join(dest,'staging-manifest.json')));
    for(const f of required) assert.ok(m.files[f==='node/node.exe'?`node/${nodeRel}`:f],f);
    fs.unlinkSync(path.join(dest,shellFiles[0]));
    assert.throws(()=>verify(dest),/resource missing/);
    fs.unlinkSync(path.join(work,'mobile/web/chisacode/daemon-client.bundle.js'));
    assert.throws(()=>stage(work,harness,node,dest),/resource missing/);
    assert.throws(()=>prepare(work,path.join(tmp,'new-work')),/silero_vad.onnx/);
  } finally {fs.rmSync(tmp,{recursive:true,force:true});}
});

test('prepare and stage reject overlapping, .staging-colliding, extended-prefix, or linked destinations without deleting source files',()=>{
  const tmp=fs.mkdtempSync(path.join(os.tmpdir(),'mobile-disjoint-'));
  const source=path.join(tmp,'source'), sentinel=path.join(source,'sentinel.txt');
  const nodeRel=process.platform==='win32'?'node.exe':'bin/node';
  const put=(p,value='fixture, never executable')=>{fs.mkdirSync(path.dirname(p),{recursive:true});fs.writeFileSync(p,value);};
  put(sentinel,'preserve');
  try {
    assert.throws(()=>prepare(source,source),/disjoint/);
    assert.throws(()=>prepare(source,path.join(source,'nested-work')),/disjoint/);
    assert.throws(()=>prepare(source,tmp),/disjoint/);
    const overlappingWork=path.join(tmp,'prepare-work');
    const embeddedModel=path.join(overlappingWork,'silero_vad.onnx');
    const protectedExtra=path.join(tmp,'protected-extra');
    put(embeddedModel,'vad-fixture');
    put(path.join(protectedExtra,'keep.txt'),'keep');
    assert.throws(()=>prepare(source,overlappingWork,embeddedModel),/disjoint/);
    assert.equal(fs.readFileSync(embeddedModel,'utf8'),'vad-fixture');
    assert.throws(()=>prepare(source,protectedExtra,'',[protectedExtra]),/disjoint/);
    assert.equal(fs.readFileSync(path.join(protectedExtra,'keep.txt'),'utf8'),'keep');
    if(process.platform==='win32') assert.throws(()=>prepare(source,`\\\\?\\${source}`),/disjoint/);
    const linkWork=path.join(tmp,'link-work');
    let linked=false;
    try {
      fs.symlinkSync(source,linkWork,process.platform==='win32'?'junction':'dir');
      linked=true;
    } catch {}
    if(linked) assert.throws(()=>prepare(source,linkWork),/symbolic-link|junction|disjoint/);
    assert.equal(fs.readFileSync(sentinel,'utf8'),'preserve');

    const work=path.join(tmp,'work.staging'), harness=path.join(tmp,'harness'), node=path.join(tmp,'node');
    for(const f of required) {
      if(f==='node/node.exe') put(path.join(node,nodeRel));
      else if(f.startsWith('node/')) put(path.join(node,f.slice(5)));
      else if(f.startsWith('vendor/deepseek-harness/')) put(path.join(harness,f.slice('vendor/deepseek-harness/'.length)));
      else put(path.join(work,f));
    }
    put(path.join(work,'node-build.json'),JSON.stringify({platform:process.platform,arch:process.arch,nodeSHA256:crypto.createHash('sha256').update(fs.readFileSync(path.join(node,nodeRel))).digest('hex')}));
    for(const badDest of [work, harness, node, path.join(work,'mobile'), path.join(tmp,'work')]) {
      assert.throws(()=>stage(work,harness,node,badDest),/disjoint/);
    }
    if(process.platform==='win32') assert.throws(()=>stage(work,harness,node,`\\\\?\\${work}`),/disjoint/);
    assert.equal(fs.readFileSync(path.join(work,'mobile/web/index.html'),'utf8'),'fixture, never executable');
    assert.equal(fs.readFileSync(path.join(harness,'apps/cli/lib/bin.js'),'utf8'),'fixture, never executable');
    assert.ok(fs.existsSync(path.join(node,nodeRel)));
  } finally {fs.rmSync(tmp,{recursive:true,force:true});}
});
