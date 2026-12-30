// Prints the licenses of the third-party code in a release file, for its THIRD-PARTY-LICENSES.
// Usage: node scripts/third-party-licenses.mjs                 the npm packages in webpup (pups-php.zip)
//        node scripts/third-party-licenses.mjs linux/amd64     also Go and the modules in pups-go for that platform
// The packages come from the builds themselves, so new dependencies are included. One without a license is an error.
import { execFileSync } from 'node:child_process';
import fs from 'node:fs';
import { createRequire } from 'node:module';
import path from 'node:path';
import { fileURLToPath } from 'node:url';

const root = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '..');
const webpup = path.join(root, 'webpup');
const platform = process.argv[2];
const sections = [];

function add(name, dirs, notice = '') {
    const texts = dirs.filter(d => fs.existsSync(d)).map(d => fs.readdirSync(d)
        .filter(f => /^(licen[sc]e|copying|notice)(\.(md|txt))?$/i.test(f))
        .map(f => fs.readFileSync(path.join(d, f), 'utf8').replace(/^\n+/, '').trimEnd())).find(t => t.length);
    if (!texts)
        throw new Error(`No license found for ${name} in ${dirs.join(', ')}`);
    sections.push([name, notice, ...texts].filter(Boolean).join('\n\n'));
}

// The same bundle as webpup/scripts/build.mjs.
const { build } = createRequire(path.join(webpup, 'package.json'))('esbuild');
const { metafile } = await build({ absWorkingDir: webpup, entryPoints: ['src/main.ts'], bundle: true, write: false, metafile: true, format: 'iife', logLevel: 'error' });
const packages = new Map();
for (const file of Object.keys(metafile.inputs)) {
    const dir = file.match(/^.*node_modules\/(?:@[^/]+\/)?[^/]+/)?.[0];
    if (dir)
        packages.set(dir, [...packages.get(dir) ?? [], path.join(webpup, file)]);
}
for (const [dir, files] of [...packages].sort()) {
    const abs = path.join(webpup, dir);
    const { name, version } = JSON.parse(fs.readFileSync(path.join(abs, 'package.json'), 'utf8'));
    // The copyright comments, which the minified build leaves out.
    const notices = files.flatMap(f => fs.readFileSync(f, 'utf8').match(/\/\*![^]*?\*\//g) ?? []);
    add(`${name} ${version} (in webpup)`, [abs], [...new Set(notices)].map(n => n.slice(3, -2).trim()).join('\n'));
}

if (platform) {
    const [GOOS, GOARCH] = platform.split('/');
    const go = (...args) => execFileSync('go', args, { cwd: path.join(root, 'pups-go'), encoding: 'utf8', env: { ...process.env, CGO_ENABLED: '0', GOOS, GOARCH } }).trim();
    const goroot = go('env', 'GOROOT');
    // Homebrew keeps Go's license one folder up.
    add(`Go ${go('env', 'GOVERSION').replace(/^go/, '')} (runtime and standard library)`, [goroot, path.dirname(fs.realpathSync(goroot))]);
    const modules = go('list', '-deps', '-f', '{{with .Module}}{{if not .Main}}{{.Path}} {{.Version}}\t{{.Dir}}{{end}}{{end}}', './cmd/pups-go');
    for (const line of [...new Set(modules.split('\n').filter(Boolean))].sort()) {
        const [name, dir] = line.split('\t');
        add(name, [dir]);
    }
}

const rule = '='.repeat(80);
console.log(`PUPS is under the MIT license, see LICENSE. It includes the following third-party software.\n\n${sections.map(s => `${rule}\n${s}\n`).join('\n')}`);
