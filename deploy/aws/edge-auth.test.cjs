const assert = require('node:assert/strict');
const crypto = require('node:crypto');
const fs = require('node:fs');
const vm = require('node:vm');
const path = require('node:path');
const template = JSON.parse(fs.readFileSync(path.join(__dirname, 'cloudfront-free.json'), 'utf8'));
// A renamed function must remain referenced by the distribution. Building the
// ARN from the stack name previously left the old function active.
for (const item of template.Resources.Distribution.Properties.DistributionConfig.DefaultCacheBehavior.FunctionAssociations) {
 const logical = item.EventType === 'viewer-request' ? 'SavedRequest' : 'SavedResponse';
 assert.deepEqual(item.FunctionARN, {'Fn::GetAtt': [logical, 'FunctionMetadata.FunctionARN']});
 assert.deepEqual(template.Resources[logical].Properties.Name, {'Fn::Sub': '${FunctionNamePrefix}-' + (item.EventType === 'viewer-request' ? 'request' : 'response')});
}
// The distribution origin identity must use a dynamic secret reference.
const originHeaders = template.Resources.Distribution.Properties.DistributionConfig.Origins[0].OriginCustomHeaders;
assert.equal(originHeaders.length, 1);
assert.equal(originHeaders[0].HeaderName, 'X-Reader-Origin-Key');
assert.deepEqual(originHeaders[0].HeaderValue, {'Fn::Sub': '{{resolve:secretsmanager:${OriginSecretArn}:SecretString:origin_key::${OriginSecretVersion}}}'});
// Synthetic fixtures only. Production credentials are never read by this test.
const auth = 'Basic ' + Buffer.from('fixture-user:fixture-only-password').toString('base64');
const epoch = crypto.createHash('sha256').update(auth).digest('hex');
const fixtures = {cookie_signing_key: 'fixture-signing-key', authorization_header: auth, credential_digest: epoch};
const code = template.Resources.SavedRequest.Properties.FunctionCode['Fn::Sub'].replace(
 /\{\{resolve:secretsmanager:\$\{OriginSecretArn\}:SecretString:([a-z_]+)::\$\{OriginSecretVersion\}\}\}/g,
 (_, key) => { assert.ok(fixtures[key]); return fixtures[key]; });
assert.ok(!code.includes('resolve:secretsmanager:'));
const rejectionLogs=[];
const fixtureNow=Date.parse('2026-12-02T04:00:00Z');
class FixtureDate extends Date {static now(){return fixtureNow;}}
const context = {console:{log: value => rejectionLogs.push(value)},require: name => {assert.equal(name,'crypto'); return crypto;}, Date:FixtureDate};
vm.runInNewContext(code, context);
assert.equal(context.AUTH, auth);
assert.equal(context.EPOCH, epoch);
function event(headers={}, cookies={}) {
 return {version:'1.0',context:{eventType:'viewer-request'},viewer:{ip:'198.51.100.10'},
  request:{method:'GET',uri:'/',querystring:{},headers:{host:{value:'fixture.example'},...headers},cookies}};
}
assert.equal(context.handler(event()).statusCode,401);
assert.equal(context.handler(event({authorization:{value:'Basic invalid'}})).statusCode,401);
const accepted=context.handler(event({authorization:{value:auth},'x-reader-client-ip':{value:'203.0.113.55'},'x-nas-saved-login':{value:'restored'}}));
assert.equal(accepted.headers['x-reader-client-ip'].value,'198.51.100.10');
assert.equal(accepted.headers['x-nas-saved-login'],undefined);
assert.equal(context.handler(event({authorization:{value:auth.replace('Basic ','basic ')}})).headers.authorization.value,auth);
const expiry=String(Math.floor(fixtureNow/1000)+600);
const signed=crypto.createHmac('sha256',fixtures.cookie_signing_key).update('nas-saved30|fixture.example|'+epoch+'|'+expiry).digest('hex');
const cookies={'__Host-nas-saved30':{value:expiry+'.'+signed}};
const restored=context.handler(event({},cookies));
assert.equal(restored.headers.authorization.value,auth);
assert.equal(restored.cookies['__Host-nas-saved30'],undefined);
assert.equal(restored.headers['x-nas-saved-login'].value,'restored');
assert.equal(context.handler(event({authorization:{value:'Basic invalid'}},cookies)).statusCode,401);
assert.equal(context.handler(event({}, {'__Host-nas-saved30':{value:expiry+'.'+'0'.repeat(64)}})).statusCode,401);
assert.equal(rejectionLogs.length,0);
assert.ok(!code.includes('NAS_AUTH_REJECT_V1'));
console.log('CloudFront edge authentication, cookie restoration and header-spoofing tests passed');
