import type { ReactNode } from "react";
import styles from "@/components/admin/admin-responsive.module.css";

export default function InnsiktLayout({ children }: { children: ReactNode }) {
  return (
    <div className={`${styles.layout} ${styles.insight}`} data-responsive-insight>
      {children}
    </div>
  );
}
