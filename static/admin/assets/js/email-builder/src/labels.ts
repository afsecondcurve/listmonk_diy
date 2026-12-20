// 每个编辑器运行在独立沙箱，初始化时只接收当前后台语言的界面文案。
let labels: Record<string, string> = {};

export function setLabels(values: Record<string, string>) {
  labels = values;
}

export function t(key: string) {
  return labels['builder.' + key] ?? key;
}
