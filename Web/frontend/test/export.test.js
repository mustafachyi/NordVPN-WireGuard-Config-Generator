import { expect, test } from 'bun:test'
import { useConfig } from '../src/composables/useConfig.js'
import { useUI } from '../src/composables/useUI.js'
import { Validators } from '../src/utils/utils.js'
import { createZipArchive } from '../src/utils/zip.js'

const server = {
  fileName: 'es1.conf',
  country: 'España',
  city: 'Málaga',
  endpoint: 'es1.nordvpn.com',
  ip: '192.0.2.1',
  publicKey: 'A'.repeat(43) + '=',
  groupMask: 3,
}

test('ZIP32 stores correct CRC, UTF-8 names and directory offsets', () => {
  const name = 'Málaga/és.conf'
  const data = '123456789'
  const zip = createZipArchive([{ name, data }, { name: 'two.conf', data: 'π' }])
  const view = new DataView(zip.buffer)
  const nameLength = new TextEncoder().encode(name).length
  const firstSize = 30 + nameLength + data.length
  const directory = view.getUint32(zip.length - 6, true)
  expect(view.getUint32(0, true)).toBe(0x04034b50)
  expect(view.getUint32(14, true)).toBe(0xcbf43926)
  expect(view.getUint16(26, true)).toBe(nameLength)
  expect(view.getUint32(firstSize + 18, true)).toBe(2)
  expect(view.getUint32(directory, true)).toBe(0x02014b50)
  expect(view.getUint32(directory + 16, true)).toBe(0xcbf43926)
  expect(view.getUint32(directory + 46 + nameLength + 42, true)).toBe(firstSize)
  expect(new TextDecoder().decode(zip.subarray(directory + 46, directory + 46 + nameLength))).toBe(name)
  expect(createZipArchive([{ name, data: new TextEncoder().encode(data) }]))
    .toEqual(createZipArchive([{ name, data }]))
})

test('ZIP rejects empty, duplicate and oversized entry names', () => {
  const entry = { name: 'one.conf', data: '' }
  expect(() => createZipArchive([])).toThrow('at least one entry')
  expect(() => createZipArchive([entry, entry])).toThrow('duplicate')
  expect(() => createZipArchive([{ ...entry, name: 'π'.repeat(32768) }])).toThrow('entry name')
})

test('batch export takes a snapshot of settings and preserves UTF-8 folder names', async () => {
  const config = useConfig()
  const originalDocument = globalThis.document
  const originalCreate = URL.createObjectURL
  const originalTimeout = globalThis.setTimeout
  const originalKey = config.privateKey.value
  const originalSettings = config.settings.value
  let archive
  let title
  try {
    globalThis.document = {
      body: { append() {} },
      createElement: () => ({ click() { title = this.download }, remove() {} }),
    }
    URL.createObjectURL = blob => { archive = blob; return 'blob:archive' }
    globalThis.setTimeout = () => 1
    config.setKey('B'.repeat(43) + '=')
    config.settings.value = { ...config.defaults, endpoint: 'station' }
    const pending = config.downloadBatch([server])
    config.setKey('')
    config.settings.value = { ...config.defaults }
    await pending
    expect(title).toBe('NordVPN_All.zip')
    const zip = await archive.arrayBuffer()
    const view = new DataView(zip)
    const pathLength = view.getUint16(26, true)
    const text = new TextDecoder()
    expect(text.decode(zip.slice(30, 30 + pathLength))).toBe('Standard_P2P/España/Málaga/es1.conf')
    const start = 30 + pathLength
    const body = text.decode(zip.slice(start, start + view.getUint32(18, true)))
    expect(body).toContain('PrivateKey=' + 'B'.repeat(43) + '=')
    expect(body).toContain('Endpoint=192.0.2.1:51820')
    await expect(config.downloadBatch([])).rejects.toThrow('No configurations found')
  } finally {
    config.settings.value = originalSettings
    config.setKey(originalKey)
    URL.createObjectURL = originalCreate
    globalThis.setTimeout = originalTimeout
    if (originalDocument === undefined) delete globalThis.document
    else globalThis.document = originalDocument
  }
})

test('DNS lists must fit a single WireGuard directive', () => {
  expect(Validators.DNS.valid('1.1.1.1, 8.8.8.8')).toBe(true)
  expect(Validators.DNS.valid('1.1.1.1,\n8.8.8.8')).toBe(false)
})

test('a superseded QR operation cannot reopen the dialog', async () => {
  const ui = useUI()
  const pending = ui.showQr(server, () => useConfig().getQrBlob(server))
  ui.closeQr()
  await pending
  expect(ui.modals.value.qr).toBe(false)
  expect(ui.qrUrl.value).toBe('')
  const qr = await useConfig().getQrBlob(server)
  expect(qr.type).toBe('image/svg+xml')
  expect(await qr.text()).toContain('<svg')
})
