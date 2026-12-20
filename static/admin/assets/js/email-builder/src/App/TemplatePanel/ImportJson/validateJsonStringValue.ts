import { t } from '../../../labels';
import { EditorConfigurationSchema, TEditorConfiguration } from '../../../documents/editor/core';

type TResult = { error: string; data?: undefined } | { data: TEditorConfiguration; error?: undefined };

export default function validateTextAreaValue(value: string): TResult {
  let jsonObject = undefined;
  try {
    jsonObject = JSON.parse(value);
  } catch {
    return { error: t('invalidJSON') };
  }

  const parseResult = EditorConfigurationSchema.safeParse(jsonObject);
  if (!parseResult.success) {
    return { error: t('invalidSchema') };
  }

  if (parseResult.data.root?.type !== 'EmailLayout') {
    return { error: t('missingRoot') };
  }

  return { data: parseResult.data };
}
