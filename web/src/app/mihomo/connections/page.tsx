import { ConnectionsView } from "@/components/mihomo/ConnectionsView";

export default function MihomoConnectionsPage() {
  return <ConnectionsView apiPrefix="/api/v1/mihomo" storageKey="msf-mihomo-connections" title="连接管理" />;
}
