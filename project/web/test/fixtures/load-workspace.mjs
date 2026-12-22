import { readFileSync } from 'node:fs'
import ts from 'typescript'

const toModule = source => `data:text/javascript,${encodeURIComponent(source)}`
const sourceURL = new URL('../../src/workspace/use-workspace.ts', import.meta.url)
const clientURL = new URL('../api/client.ts', sourceURL)
const typesURL = new URL('../api/types.ts', sourceURL)

// Workspace behavior tests start signed out and opt in to signed-in flows.
// Stub only session bootstrap and the background payment capability check.
const signedOutClient = `export class ApiClient extends RealApiClient {
  async me() { if (this.hasSession()) return super.me(); throw new ApiError('请先登录', 401) }
  async paymentStatus() { return { enabled: false } }
}`

export async function loadWorkspace(apiClientSource = signedOutClient) {
  const apiURL = toModule(`
    export * from '${typesURL}'; export * from '${clientURL}';
    import { ApiClient as RealApiClient, ApiError } from '${clientURL}';
    ${apiClientSource}
  `)
  const js = ts.transpileModule(readFileSync(sourceURL, 'utf8'), {
    compilerOptions: { module: ts.ModuleKind.ESNext, target: ts.ScriptTarget.ES2022 },
  }).outputText
  const linked = js.replace(/from ['"]([^'"]+)['"]/g, (_, specifier) => {
    const url = specifier === 'vue' ? import.meta.resolve('vue') : specifier === '../api' ? apiURL
      : new URL(specifier.endsWith('.ts') ? specifier : `${specifier}.ts`, sourceURL).href
    return `from ${JSON.stringify(url)}`
  })
  return (await import(toModule(`import.meta.env = {};\n${linked}`))).useWorkspace
}
