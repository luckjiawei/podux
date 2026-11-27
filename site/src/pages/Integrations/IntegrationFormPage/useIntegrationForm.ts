import { useState, useEffect } from "react";
import { useNavigate, useParams } from "react-router-dom";
import { useTranslation } from "react-i18next";
import { apiGet, apiPatch, apiPost } from "../../../lib/api";
import { toast } from "sonner";

export interface IntegrationFormData {
  name: string;
  integrationsType: "cloudflare";
  credentials: string;
}

const defaultData: IntegrationFormData = {
  name: "",
  integrationsType: "cloudflare",
  credentials: "",
};

async function readError(res: Response, fallback: string): Promise<string> {
  try {
    const data = await res.json();
    if (data?.error) return String(data.error);
  } catch {
    // ignore non-JSON bodies
  }
  return fallback;
}

export function useIntegrationForm() {
  const navigate = useNavigate();
  const { id } = useParams<{ id: string }>();
  const isEditing = !!id;
  const { t } = useTranslation();

  const [formData, setFormData] = useState<IntegrationFormData>(defaultData);
  const [errors, setErrors] = useState<Record<string, string>>({});
  const [submitting, setSubmitting] = useState(false);
  const [loadingRecord, setLoadingRecord] = useState(isEditing);

  useEffect(() => {
    if (!id) return;
    setLoadingRecord(true);
    apiGet(`/api/integrations/${id}`)
      .then(async (res) => {
        if (!res.ok) throw new Error(await readError(res, t("integration.loadFailed")));
        const record = await res.json();
        setFormData({
          name: record.name || "",
          integrationsType: record.integrationsType || "cloudflare",
          // The API only returns a masked token; keep the field empty so it is
          // not overwritten unless the user types a new one.
          credentials: "",
        });
      })
      .catch(() => {
        toast.error(t("integration.loadFailed"));
        navigate("/integrations");
      })
      .finally(() => setLoadingRecord(false));
  }, [id, navigate, t]);

  const handleChange = (field: keyof IntegrationFormData, value: string) => {
    setFormData((prev) => ({ ...prev, [field]: value }));
    if (field === "name") {
      setErrors((prev) => ({ ...prev, name: value ? "" : t("integration.required") }));
    }
    if (field === "credentials" && !isEditing) {
      setErrors((prev) => ({ ...prev, credentials: value ? "" : t("integration.required") }));
    }
  };

  const validate = (): boolean => {
    const newErrors: Record<string, string> = {};
    if (!formData.name.trim()) newErrors.name = t("integration.required");
    // When editing, an empty token means "keep the stored one".
    if (!isEditing && !formData.credentials.trim()) {
      newErrors.credentials = t("integration.required");
    }
    setErrors(newErrors);
    return Object.keys(newErrors).length === 0;
  };

  const handleSubmit = async () => {
    if (!validate()) return;

    try {
      setSubmitting(true);
      const payload: Record<string, string> = {
        name: formData.name.trim(),
        integrationsType: formData.integrationsType,
      };
      if (formData.credentials.trim()) {
        payload.credentials = formData.credentials.trim();
      }

      const res = isEditing
        ? await apiPatch(`/api/integrations/${id}`, payload)
        : await apiPost("/api/integrations", payload);

      if (!res.ok) {
        throw new Error(
          await readError(res, t("integration.saveFailed"))
        );
      }

      toast.success(
        isEditing
          ? t("integration.updateSuccess")
          : t("integration.createSuccess")
      );
      navigate("/integrations");
    } catch (err) {
      toast.error(err instanceof Error ? err.message : t("integration.saveFailed"));
    } finally {
      setSubmitting(false);
    }
  };

  return {
    isEditing,
    formData,
    errors,
    submitting,
    loadingRecord,
    handleChange,
    handleSubmit,
    navigate,
  };
}
