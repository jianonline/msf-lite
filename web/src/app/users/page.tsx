"use client";

import { useEffect } from "react";
import { useRouter } from "next/navigation";

export function UsersSettingsPanel() {
  const router = useRouter();
  useEffect(() => {
    router.replace("/settings?tab=profile");
  }, [router]);
  return null;
}

export default function UsersPage() {
  return <UsersSettingsPanel />;
}
