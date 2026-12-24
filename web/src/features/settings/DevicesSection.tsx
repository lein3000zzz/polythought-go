import { Copy, Smartphone } from 'lucide-react'
import { QRCodeSVG } from 'qrcode.react'
import { useEffect, useState } from 'react'
import { toast } from 'sonner'

import { errorMessage } from '@/api/client'
import {
  useCreatePairing,
  useDevices,
  useRevokeDevice,
  useTestDevicePush,
  type Device,
  type Pairing,
} from '@/api/devices'
import { ConfirmDialog } from '@/components/ConfirmDialog'
import { ErrorAlert } from '@/components/ErrorAlert'
import { Alert, AlertDescription, AlertTitle } from '@/components/ui/alert'
import { Button } from '@/components/ui/button'
import { Skeleton } from '@/components/ui/skeleton'
import {
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from '@/components/ui/table'
import { formatDateTime } from '@/lib/format'

import { jumpId } from './pages'

const platforms: Record<string, string> = { android: 'Android', ios: 'iOS' }

/** How a phone takes alerts, as the list shows it. */
const pushLabels: Record<Device['push'], string> = {
  off: 'Off',
  fcm: 'Firebase',
  unifiedpush: 'UnifiedPush',
}

/** A code out, with the phones there were as it was made: a new one is the code's. */
type Out = Pairing & { before: string[] }

/**
 * Phones signed in with the companion app: listed, signed out, and connected by a QR
 * code or a code to type.
 */
export function DevicesSection() {
  const [out, setOut] = useState<Out>()
  const [expired, setExpired] = useState(false)
  // A phone that signed in while the code was out used it.
  const newOne = (list?: Device[]) => out && list?.find((d) => !out.before.includes(d.id))
  const devices = useDevices((list) => !expired && !!out && !newOne(list))
  const create = useCreatePairing()
  const revoke = useRevokeDevice()
  const testPush = useTestDevicePush()
  const [revoking, setRevoking] = useState<Device>()
  const connected = newOne(devices.data)

  // The code stops working at its time.
  useEffect(() => {
    if (!out) return

    const left = Date.parse(out.expiresAt) - Date.now()
    const timer = setTimeout(() => setExpired(true), Math.max(0, left))

    return () => clearTimeout(timer)
  }, [out])

  // A phone new to the list used the code, so the list must be there first: without it,
  // a phone signed in already would be taken for the new one.
  const listed = devices.data !== undefined

  const connect = () => {
    const before = devices.data?.map((d) => d.id)
    if (!before) return

    create.mutate(undefined, {
      onSuccess: (pairing) => {
        setExpired(false)
        setOut({ ...pairing, before })
      },
    })
  }

  const copy = (text: string, what: string) =>
    void navigator.clipboard.writeText(text).then(() => toast.success(`${what} copied`))

  const sendTest = (d: Device) =>
    testPush.mutate(d.id, {
      onSuccess: () => toast.success(`Test alert sent to ${d.name}`),
      onError: (error) => toast.error(errorMessage(error)),
    })

  return (
    <section id={jumpId('devices')} className="flex flex-col gap-4">
      <div>
        <h2 className="font-medium">Devices</h2>
        <p className="text-sm text-muted-foreground">
          Phones signed in with the Polythought app. A phone shows your workflows and alerts, and
          does what lowers risk, such as switching a workflow off or turning the kill switch on. To
          approve a held action, turn the kill switch off, or switch on or run a workflow, it asks
          for your fingerprint or screen lock first. Wallets, tokens and settings stay here. A phone
          you stop using signs itself out after a while.
        </p>
        <p className="mt-2 text-sm text-muted-foreground">
          A phone takes alerts once you turn them on in the app. Which kinds it gets, you choose
          under Notifications.
        </p>
      </div>

      <div id={jumpId('connect-phone')} className="flex flex-col items-start gap-2">
        {create.isError && <ErrorAlert error={create.error} />}
        {!out && (
          <Button variant="outline" disabled={create.isPending || !listed} onClick={connect}>
            <Smartphone />
            Connect a phone
          </Button>
        )}
      </div>

      {out && connected && (
        <Alert role="status">
          <Smartphone />
          <AlertTitle>{connected.name} is connected</AlertTitle>
          <AlertDescription>
            <Button variant="ghost" size="sm" onClick={() => setOut(undefined)}>
              Done
            </Button>
          </AlertDescription>
        </Alert>
      )}

      {out && !connected && (
        <Alert>
          <Smartphone />
          <AlertTitle>
            {expired ? 'This code expired' : 'Scan this code with the Polythought app'}
          </AlertTitle>
          <AlertDescription className="flex flex-col gap-4">
            {expired ? (
              <div className="flex gap-2">
                <Button size="sm" disabled={create.isPending || !listed} onClick={connect}>
                  New code
                </Button>
                <Button variant="ghost" size="sm" onClick={() => setOut(undefined)}>
                  Close
                </Button>
              </div>
            ) : (
              <>
                <p>
                  In the app, add a server and scan the QR code, or type the address and the code.
                  It signs one phone in to your account, once, until {formatDateTime(out.expiresAt)}
                  . This page notices when it is done.
                </p>
                <div className="flex flex-wrap items-start gap-6">
                  <div className="rounded-md bg-white p-3">
                    <QRCodeSVG
                      value={out.qr}
                      size={176}
                      marginSize={0}
                      bgColor="#ffffff"
                      fgColor="#000000"
                      title="QR code that connects a phone to your account"
                      role="img"
                      aria-label="QR code that connects a phone to your account"
                    />
                  </div>
                  <dl className="flex flex-col gap-3 text-sm">
                    <div className="flex flex-col gap-1">
                      <dt className="text-muted-foreground">Server address</dt>
                      <dd className="flex items-center gap-2">
                        <code className="rounded bg-muted px-2 py-1 font-mono text-xs">
                          {out.server}
                        </code>
                        <Button
                          variant="ghost"
                          size="sm"
                          aria-label="Copy the server address"
                          onClick={() => copy(out.server, 'Address')}
                        >
                          <Copy />
                        </Button>
                      </dd>
                    </div>
                    <div className="flex flex-col gap-1">
                      <dt className="text-muted-foreground">Code</dt>
                      <dd className="flex items-center gap-2">
                        <code
                          className="rounded bg-muted px-2 py-1 font-mono text-base tracking-wider"
                          data-testid="pairing-code"
                        >
                          {out.code}
                        </code>
                        <Button
                          variant="ghost"
                          size="sm"
                          aria-label="Copy the code"
                          onClick={() => copy(out.code, 'Code')}
                        >
                          <Copy />
                        </Button>
                      </dd>
                    </div>
                  </dl>
                </div>
                <div>
                  <Button variant="ghost" size="sm" onClick={() => setOut(undefined)}>
                    Cancel
                  </Button>
                </div>
              </>
            )}
          </AlertDescription>
        </Alert>
      )}

      {devices.isPending && <Skeleton className="h-24" />}
      {devices.isError && (
        <ErrorAlert error={devices.error} onRetry={() => void devices.refetch()} />
      )}
      {devices.data?.length === 0 && (
        <p className="text-sm text-muted-foreground">No phones signed in.</p>
      )}

      {devices.data && devices.data.length > 0 && (
        <Table>
          <TableHeader>
            <TableRow>
              <TableHead>Name</TableHead>
              <TableHead>Platform</TableHead>
              <TableHead>Added</TableHead>
              <TableHead>Last seen</TableHead>
              <TableHead>Alerts</TableHead>
              <TableHead>
                <span className="sr-only">Sign out</span>
              </TableHead>
            </TableRow>
          </TableHeader>
          <TableBody>
            {devices.data.map((d) => (
              <TableRow key={d.id} id={jumpId(`device-${d.id}`)}>
                <TableCell className="font-medium">{d.name}</TableCell>
                <TableCell>{platforms[d.platform] ?? d.platform}</TableCell>
                <TableCell>{formatDateTime(d.createdAt)}</TableCell>
                <TableCell>{formatDateTime(d.lastSeenAt)}</TableCell>
                <TableCell>
                  <div className="flex items-center gap-2">
                    <span className={d.push === 'off' ? 'text-muted-foreground' : undefined}>
                      {pushLabels[d.push] ?? d.push}
                    </span>
                    {d.push !== 'off' && (
                      <Button
                        variant="ghost"
                        size="sm"
                        aria-label={`Send a test alert to ${d.name}`}
                        disabled={testPush.isPending && testPush.variables === d.id}
                        onClick={() => sendTest(d)}
                      >
                        Test
                      </Button>
                    )}
                  </div>
                </TableCell>
                <TableCell className="text-right">
                  <Button
                    variant="ghost"
                    size="sm"
                    className="text-destructive"
                    aria-label={`Revoke ${d.name}`}
                    onClick={() => setRevoking(d)}
                  >
                    Revoke
                  </Button>
                </TableCell>
              </TableRow>
            ))}
          </TableBody>
        </Table>
      )}

      <ConfirmDialog
        open={revoking !== undefined}
        title={`Revoke “${revoking?.name}”?`}
        description="The phone is signed out at once. It can be connected again with a new code."
        confirm="Revoke"
        destructive
        onCancel={() => setRevoking(undefined)}
        onConfirm={() =>
          revoking &&
          revoke.mutate(revoking.id, {
            onSuccess: () => {
              setRevoking(undefined)
              toast.success('Phone signed out')
            },
            onError: (error) => toast.error(errorMessage(error)),
          })
        }
      />
    </section>
  )
}
