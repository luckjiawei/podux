import { useState, useEffect } from "react";
import { useImport, type ImportSourceMode } from "./useImport";
import { ImportPageView } from "./ImportPage.view";

export function ImportPage({ mode = "toml" }: { mode?: ImportSourceMode }) {
  const importState = useImport(mode);
  const [visible, setVisible] = useState(false);

  useEffect(() => {
    const timer = setTimeout(() => setVisible(true), 100);
    return () => clearTimeout(timer);
  }, []);

  return <ImportPageView {...importState} visible={visible} />;
}
