// A stand-in AI tool: reads the prompt on stdin and replies with a short draft after a pause.
let prompt = "";
for await (const chunk of process.stdin) prompt += chunk;
const name = /^- name: (.+)$/m.exec(prompt)?.[1]?.trim() ?? "there";
await new Promise((resolve) => setTimeout(resolve, Number(process.env.FAKE_AGENT_MS ?? 300)));
process.stdout.write(`Hi ${name}, great meeting you. Coffee in January?`);
