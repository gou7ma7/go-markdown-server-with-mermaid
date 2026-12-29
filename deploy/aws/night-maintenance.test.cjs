const assert = require('node:assert/strict');
const crypto = require('node:crypto');
const fs = require('node:fs');
const vm = require('node:vm');
const path = require('node:path');
const template = JSON.parse(fs.readFileSync(path.join(__dirname,'cloudfront-free.json'),'utf8'));
const auth = 'Basic '+Buffer.from('fixture-user:fixture-only-password').toString('base64');
const epoch = crypto.createHash('sha256').update(auth).digest('hex');
const fixtures = {cookie_signing_key:'fixture-signing-key',authorization_header:auth,credential_digest:epoch};
const code = template.Resources.SavedRequest.Properties.FunctionCode['Fn::Sub'].replace(
 /\{\{resolve:secretsmanager:\$\{OriginSecretArn\}:SecretString:([a-z_]+)::\$\{OriginSecretVersion\}\}\}/g,
 (_,key)=>fixtures[key]);
assert.ok(!code.includes('resolve:secretsmanager:'));
// Preserve Unicode output while keeping the uploaded source ASCII for template round trips.
assert.ok([...code].every(ch => ch.charCodeAt(0) < 128));
let now = Date.parse('2026-12-29T15:00:00Z');
class FixtureDate extends Date { static now(){return now;} }
const logs=[];
const context={Date:FixtureDate,require:name=>{assert.equal(name,'crypto');return crypto;},console:{log:x=>logs.push(x)}};
vm.runInNewContext(code,context);
function event(headers={},uri='/',cookies={}) {
 return {viewer:{ip:'198.51.100.10'},request:{uri,method:'GET',querystring:{},headers:{host:{value:'fixture.example'},...headers},cookies}};
}
assert.equal(context.scheduledNightInfo(Date.parse('2026-12-29T14:59:59Z')).active,false);
assert.equal(context.scheduledNightInfo(Date.parse('2026-12-29T15:00:00Z')).retryAfter,28800);
assert.equal(context.scheduledNightInfo(Date.parse('2026-12-29T22:59:59Z')).retryAfter,1);
assert.equal(context.scheduledNightInfo(Date.parse('2026-12-29T23:00:00Z')).active,false);
assert.equal(context.scheduledNightInfo(Date.parse('2026-12-29T14:00:00Z')).active,false); // 22:00 stays online
assert.equal(context.scheduledNightInfo(Date.parse('2026-12-29T23:30:00Z')).active,false); // 07:30 stays online
const anonymous=context.handler(event());
assert.equal(anonymous.statusCode,503);
assert.equal(anonymous.headers['retry-after'].value,'28800');
assert.ok(anonymous.body.data.includes('网站休息中'));
assert.ok(anonymous.body.data.includes('23:00') && anonymous.body.data.includes('07:00'));
assert.equal(logs.length,0);
assert.ok(!code.includes('NAS_AUTH_REJECT_V1'));
const accepted=context.handler(event({authorization:{value:auth}}));
assert.equal(accepted.statusCode,503);
assert.equal(logs.length,0);
const api=context.handler(event({authorization:{value:auth}},'/api/v1/sync/info'));
assert.equal(api.statusCode,503);
assert.equal(JSON.parse(api.body.data).error,'scheduled_shutdown');
assert.equal(api.headers['content-type'].value,'application/json; charset=utf-8');
const expiry=String(Math.floor(now/1000)+600);
const signature=crypto.createHmac('sha256',fixtures.cookie_signing_key).update('nas-saved30|fixture.example|'+epoch+'|'+expiry).digest('hex');
const remembered=context.handler(event({},'/',{'__Host-nas-saved30':{value:expiry+'.'+signature}}));
assert.equal(remembered.statusCode,503);
assert.equal(logs.length,0);
now=Date.parse('2026-12-29T23:00:00Z');
const daytime=context.handler(event({authorization:{value:auth}}));
assert.equal(daytime.statusCode,undefined);
assert.equal(daytime.headers.authorization.value,auth);
assert.equal(context.handler(event()).statusCode,401);
console.log('Night page, API 503, clock boundaries and authentication without emergency-stop logging passed');
