// Stand-ins for the phone in every test: what it keeps in SecureStore and in files, its
// keystore, its screen lock, its camera and its network.

/** SecureStore's values, per test. */
export const mockSecureValues = new Map<string, string>()

jest.mock('expo-secure-store', () => ({
  getItemAsync: jest.fn(async (key: string) => mockSecureValues.get(key) ?? null),
  setItemAsync: jest.fn(async (key: string, value: string) => {
    mockSecureValues.set(key, value)
  }),
  deleteItemAsync: jest.fn(async (key: string) => {
    mockSecureValues.delete(key)
  }),
}))

/** The files the app wrote, by path. */
export const mockFiles = new Map<string, string>()

jest.mock('expo-file-system', () => {
  const join = (parts: unknown[]) =>
    parts.map((p) => (typeof p === 'string' ? p : (p as { uri: string }).uri)).join('/')

  class Directory {
    uri: string
    constructor(...parts: unknown[]) {
      this.uri = join(parts)
    }
    get exists() {
      return true
    }
    create() {}
  }

  class File {
    uri: string
    constructor(...parts: unknown[]) {
      this.uri = join(parts)
    }
    get exists() {
      return mockFiles.has(this.uri)
    }
    write(text: string) {
      mockFiles.set(this.uri, text)
    }
    async text() {
      return mockFiles.get(this.uri) ?? ''
    }
    delete() {
      mockFiles.delete(this.uri)
    }
  }

  return { Directory, File, Paths: { document: new Directory('document') } }
})

/** The keystore's keys, by alias. */
export const mockKeystore = new Set<string>()

jest.mock('@modules/device-key', () => ({
  DeviceKey: {
    createKey: jest.fn(async (alias: string) => {
      mockKeystore.add(alias)
      // A P-256 public key, SPKI DER in base64, as the keystore gives one.
      return 'MFkwEwYHKoZIzj0CAQYIKoZIzj0DAQcDQgAE' + 'A'.repeat(84) + '=='
    }),
    deleteKey: jest.fn(async (alias: string) => {
      mockKeystore.delete(alias)
    }),
    hasKey: jest.fn(async (alias: string) => mockKeystore.has(alias)),
    sign: jest.fn(async () => 'MEUCIQ=='),
  },
}))

jest.mock('expo-local-authentication', () => ({
  SecurityLevel: { NONE: 0, SECRET: 1, BIOMETRIC_WEAK: 2, BIOMETRIC_STRONG: 3 },
  getEnrolledLevelAsync: jest.fn(async () => 3),
  authenticateAsync: jest.fn(async () => ({ success: true })),
}))

jest.mock('@react-native-community/netinfo', () =>
  require('@react-native-community/netinfo/jest/netinfo-mock.js'),
)

/** The camera: its permission, and what scans a code as the camera would. */
type Permission = { granted: boolean; canAskAgain: boolean }
export const mockCamera: {
  permission: Permission
  request: jest.Mock<Promise<Permission>, []>
  scan(data: string): void
} = {
  permission: { granted: true, canAskAgain: true },
  request: jest.fn(async () => mockCamera.permission),
  scan: () => {
    throw new Error('the camera is not on screen')
  },
}

jest.mock('expo-camera', () => ({
  useCameraPermissions: () => [mockCamera.permission, mockCamera.request],
  CameraView: ({ onBarcodeScanned }: { onBarcodeScanned(e: { data: string }): void }) => {
    mockCamera.scan = (data: string) => onBarcodeScanned({ data })
    return null
  },
}))

/** Where screens went: the router's calls, and the page's parameters. */
export const mockRouter = {
  push: jest.fn(),
  replace: jest.fn(),
  back: jest.fn(),
  dismissAll: jest.fn(),
  canDismiss: jest.fn(() => false),
}
export const mockParams: { current: Record<string, string> } = { current: {} }

jest.mock('expo-router', () => ({
  useRouter: () => mockRouter,
  useLocalSearchParams: () => mockParams.current,
  Stack: { Screen: () => null },
  Redirect: ({ href }: { href: unknown }) => {
    mockRouter.replace(href)
    return null
  },
}))

beforeEach(() => {
  mockSecureValues.clear()
  mockFiles.clear()
  mockKeystore.clear()
  mockParams.current = {}
  mockCamera.permission = { granted: true, canAskAgain: true }
  for (const fn of Object.values(mockRouter)) fn.mockClear()
})
