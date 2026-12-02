import { ConnectionsView } from "@/components/mihomo/ConnectionsView";

export default function SingBoxConnectionsPage() {
  return <ConnectionsView apiPrefix="/api/v1/singbox" storageKey="msf-singbox-connections" title="连接管理" />;
}
