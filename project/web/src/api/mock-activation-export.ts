// The production API writes the workbook on the server. This small ZIP writer
// is only used by the in-memory development fixture so the demo can download it.
import type { OperatorCode } from './types'

const mime = 'application/vnd.openxmlformats-officedocument.spreadsheetml.sheet'
const enc = new TextEncoder()
const sheetMime = 'application/vnd.openxmlformats-officedocument.spreadsheetml'
const spreadsheet = 'http://schemas.openxmlformats.org/spreadsheetml/2006/main'
const documentRelations = 'http://schemas.openxmlformats.org/officeDocument/2006/relationships'
const packageRelations = 'http://schemas.openxmlformats.org/package/2006/relationships'

function crc32(bytes: Uint8Array) {
  let crc = 0xffffffff
  for (const byte of bytes) {
    crc ^= byte
    for (let i = 0; i < 8; i++) crc = (crc >>> 1) ^ (crc & 1 ? 0xedb88320 : 0)
  }
  return (crc ^ 0xffffffff) >>> 0
}

function zip(parts: Record<string, string>) {
  const files: BlobPart[] = [], central: BlobPart[] = []
  let offset = 0, directoryLength = 0
  for (const [path, text] of Object.entries(parts)) {
    const name = enc.encode(path), data = enc.encode(text), crc = crc32(data)
    const local = new DataView(new ArrayBuffer(30)), entry = new DataView(new ArrayBuffer(46))
    local.setUint32(0, 0x04034b50, true); local.setUint16(4, 20, true)
    local.setUint32(14, crc, true); local.setUint32(18, data.length, true); local.setUint32(22, data.length, true); local.setUint16(26, name.length, true)
    entry.setUint32(0, 0x02014b50, true); entry.setUint16(4, 20, true); entry.setUint16(6, 20, true)
    entry.setUint32(16, crc, true); entry.setUint32(20, data.length, true); entry.setUint32(24, data.length, true); entry.setUint16(28, name.length, true); entry.setUint32(42, offset, true)
    files.push(local.buffer, name, data); central.push(entry.buffer, name)
    offset += local.byteLength + name.length + data.length
    directoryLength += entry.byteLength + name.length
  }
  const end = new DataView(new ArrayBuffer(22)), count = Object.keys(parts).length
  end.setUint32(0, 0x06054b50, true); end.setUint16(8, count, true); end.setUint16(10, count, true)
  end.setUint32(12, directoryLength, true); end.setUint32(16, offset, true)
  return new Blob([...files, ...central, end.buffer], { type: mime })
}

export function mockActivationExport(records: OperatorCode[]) {
  const xml = (value: string) => value.replaceAll('&', '&amp;').replaceAll('<', '&lt;').replaceAll('>', '&gt;')
  const utc = (value: string | null) => value ? new Date(value).toISOString().slice(0, 19).replace('T', ' ') : '—'
  const durations: Record<string, string> = { '1d': '1 天', '7d': '7 天', '1mo': '1 个月', '1y': '1 年' }
  const statuses: Record<string, string> = { unused: '未使用', redeemed: '已兑换', revoked: '已撤销' }
  const rows = [
    ['激活码', '有效期', '状态', '创建时间（UTC）', '兑换用户 ID', '兑换时间（UTC）'],
    ...records.map(item => [item.Status === 'unused' && item.Code ? item.Code : item.Prefix, durations[item.Duration] || '未知期限', statuses[item.Status] || '未知状态', utc(item.CreatedAt), item.RedeemedUserID || '—', utc(item.RedeemedAt)]),
  ]
  const cells = rows.map(row => `<row>${row.map(value => `<c t="inlineStr"><is><t>${xml(value)}</t></is></c>`).join('')}</row>`).join('')
  return zip({
    '[Content_Types].xml': `<Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types"><Default Extension="rels" ContentType="application/vnd.openxmlformats-package.relationships+xml"/><Default Extension="xml" ContentType="application/xml"/><Override PartName="/xl/workbook.xml" ContentType="${sheetMime}.sheet.main+xml"/><Override PartName="/xl/worksheets/sheet1.xml" ContentType="${sheetMime}.worksheet+xml"/></Types>`,
    '_rels/.rels': `<Relationships xmlns="${packageRelations}"><Relationship Id="rId1" Type="${documentRelations}/officeDocument" Target="xl/workbook.xml"/></Relationships>`,
    'xl/workbook.xml': `<workbook xmlns="${spreadsheet}" xmlns:r="${documentRelations}"><sheets><sheet name="运营激活码库存" sheetId="1" r:id="rId1"/></sheets></workbook>`,
    'xl/_rels/workbook.xml.rels': `<Relationships xmlns="${packageRelations}"><Relationship Id="rId1" Type="${documentRelations}/worksheet" Target="worksheets/sheet1.xml"/></Relationships>`,
    'xl/worksheets/sheet1.xml': `<worksheet xmlns="${spreadsheet}"><sheetData>${cells}</sheetData></worksheet>`,
  })
}
