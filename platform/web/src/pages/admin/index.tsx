import { Navigate, Route, Routes } from 'react-router-dom'
import { Access } from './Access'
import { AdminLayout } from './AdminLayout'
import { AdminRequests } from './AdminRequests'
import { AlacRepair } from './AlacRepair'
import { Assets } from './Assets'
import { Backups } from './Backups'
import { CloudLibrary } from './CloudLibrary'
import { Dashboard } from './Dashboard'
import { Deliveries } from './Deliveries'
import { Library } from './Library'
import { Maintenance } from './Maintenance'
import { Providers } from './Providers'
import { Queue } from './Queue'
import { RemoteStore } from './RemoteStore'
import { Rights } from './Rights'
import { Storage } from './Storage'
import { Telegram } from './Telegram'
import { Upload } from './Upload'
import { Users } from './Users'

/** The operator's console, loaded only when it is opened. */
export default function Admin() {
  return (
    <Routes>
      <Route element={<AdminLayout />}>
        <Route index element={<Dashboard />} />
        <Route path="queue" element={<Queue />} />
        <Route path="requests" element={<AdminRequests />} />
        <Route path="deliveries" element={<Deliveries />} />
        <Route path="telegram" element={<Telegram />} />
        <Route path="library" element={<Library />} />
        <Route path="cloud" element={<CloudLibrary />} />
        <Route path="alac-repair" element={<AlacRepair />} />
        <Route path="upload" element={<Upload />} />
        <Route path="assets" element={<Assets />} />
        <Route path="rights" element={<Rights />} />
        <Route path="users" element={<Users />} />
        <Route path="storage" element={<Storage />} />
        <Route path="remote-store" element={<RemoteStore />} />
        <Route path="providers" element={<Providers />} />
        <Route path="maintenance" element={<Maintenance />} />
        <Route path="access" element={<Access />} />
        <Route path="backups" element={<Backups />} />
        <Route path="*" element={<Navigate to="/admin" replace />} />
      </Route>
    </Routes>
  )
}
