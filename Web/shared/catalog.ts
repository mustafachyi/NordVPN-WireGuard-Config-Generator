const MAX_SERVERS = 16_384
const KEY_LENGTH = 43
const INVALID_KEY_CHARACTER = /[^A-Za-z0-9+/]/
const IDENTIFIER_PATTERN = /^[A-Za-z0-9._-]+$/
const HOSTNAME_PATTERN = /^[A-Za-z0-9.-]+$/

type ServerVisitor = (server: {
  identifier: string | number
  hostname: string
  suffix: string
  publicKey: string
  ip: number
  groupMask: number
  load: number
}) => void

type CityVisitor = (country: string, code: string, city: string) => ServerVisitor

function inRange(value: unknown, maximum: number): value is number {
  return typeof value === 'number' && Number.isInteger(value) && value >= 0 && value <= maximum
}

export function validateCatalog(payload: unknown, visitCity?: CityVisitor): void {
  if (!Array.isArray(payload) || payload.length !== 2) {
    throw new Error('Invalid server catalog')
  }

  const [keys, countries] = payload
  if (
    typeof keys !== 'string' || !keys.length || keys.length % KEY_LENGTH
    || keys.length > MAX_SERVERS * KEY_LENGTH || INVALID_KEY_CHARACTER.test(keys)
    || !Array.isArray(countries) || !countries.length
  ) {
    throw new Error('Invalid server catalog')
  }

  const lastKey = keys.length / KEY_LENGTH - 1
  let count = 0

  for (const country of countries) {
    if (
      !Array.isArray(country) || country.length !== 3
      || typeof country[0] !== 'string' || !country[0]
      || typeof country[1] !== 'string' || !/^[a-z]{2}$/i.test(country[1])
      || !Array.isArray(country[2]) || !country[2].length
    ) {
      throw new Error('Invalid country data')
    }

    for (const city of country[2]) {
      if (
        !Array.isArray(city) || city.length < 5 || typeof city[0] !== 'string' || !city[0]
        || !inRange(city[1], lastKey) || !inRange(city[2], 31)
      ) {
        throw new Error('Invalid city data')
      }

      const tail = city[city.length - 1]
      const exceptions = Array.isArray(tail) ? tail : null
      const end = city.length - (exceptions ? 1 : 0)
      count += (end - 3) / 2
      if ((end - 3) % 2 !== 0 || count > MAX_SERVERS) {
        throw new Error('Invalid packed server data')
      }

      const visit = visitCity?.(country[0], country[1], city[0])
      let ip = 0
      let lastNumber = 0
      let exceptionIndex = 0

      for (let i = 3; i < end; i += 2) {
        const packed = city[i]
        const delta = city[i + 1]
        if (
          !Number.isInteger(packed) || packed < -128 || packed > 0x7fffffff
          || (packed & 127) > 100 || !Number.isInteger(delta)
          || !inRange(ip + delta, 0xffffffff)
        ) {
          throw new Error('Invalid server data')
        }

        ip += delta
        let identifier: string | number
        let keyIndex = city[1]
        let groupMask = city[2]
        let hostname = ''
        let suffix = ''

        if (packed < 0) {
          const exception = exceptions?.[exceptionIndex++]
          if (!Array.isArray(exception) || !exception.length || exception.length > 5) {
            throw new Error('Invalid server exception data')
          }

          identifier = exception[0]
          if (inRange(identifier, Number.MAX_SAFE_INTEGER)) {
            lastNumber = identifier
          } else if (typeof identifier !== 'string' || !IDENTIFIER_PATTERN.test(identifier)) {
            throw new Error('Invalid server identifier')
          }

          if (exception.length > 1 && exception[1] !== -1) {
            if (!inRange(exception[1], lastKey)) throw new Error('Invalid public key reference')
            keyIndex = exception[1]
          }
          if (exception.length > 2 && exception[2] !== -1) {
            if (!inRange(exception[2], 31)) throw new Error('Invalid server group')
            groupMask = exception[2]
          }
          if (exception.length > 3) {
            hostname = exception[3]
            if (typeof hostname !== 'string' || (hostname && !HOSTNAME_PATTERN.test(hostname))) {
              throw new Error('Invalid server hostname')
            }
          }
          if (exception.length > 4) {
            suffix = exception[4]
            if (typeof suffix !== 'string' || (suffix && !IDENTIFIER_PATTERN.test(suffix))) {
              throw new Error('Invalid server suffix')
            }
          }
        } else {
          lastNumber += packed >> 7
          if (!Number.isSafeInteger(lastNumber)) throw new Error('Invalid server number')
          identifier = lastNumber
        }

        visit?.({
          identifier,
          hostname,
          suffix,
          publicKey: `${keys.slice(keyIndex * KEY_LENGTH, (keyIndex + 1) * KEY_LENGTH)}=`,
          ip,
          groupMask,
          load: packed & 127,
        })
      }

      if (exceptionIndex !== (exceptions?.length ?? 0)) {
        throw new Error('Invalid server exception count')
      }
    }
  }
}
