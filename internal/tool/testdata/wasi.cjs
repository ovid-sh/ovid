const { WASI } = require('node:wasi')
const { readFileSync } = require('node:fs')

const [root, ...args] = process.argv.slice(2)
const wasi = new WASI({ version: 'preview1', args, preopens: { '/': root } })
const program = new WebAssembly.Module(readFileSync(args[0]))
process.exitCode = wasi.start(new WebAssembly.Instance(program, wasi.getImportObject()))
