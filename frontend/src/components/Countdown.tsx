import { useEffect, useRef, useState } from "react";

interface Props {
  to: string;
  onExpire?: () => void;
  format?: "clock" | "long";
  className?: string;
}

function parts(ms: number) {
  const total = Math.max(0, Math.floor(ms / 1000));
  const days = Math.floor(total / 86400);
  const hours = Math.floor((total % 86400) / 3600);
  const minutes = Math.floor((total % 3600) / 60);
  const seconds = total % 60;
  return { days, hours, minutes, seconds, total };
}

export function Countdown({ to, onExpire, format = "clock", className }: Props) {
  const [now, setNow] = useState(() => Date.now());
  const fired = useRef(false);

  useEffect(() => {
    fired.current = false;
    setNow(Date.now());
    const timer = window.setInterval(() => setNow(Date.now()), 1000);
    return () => window.clearInterval(timer);
  }, [to]);

  const target = new Date(to).getTime();
  const p = parts(target - now);

  useEffect(() => {
    if (p.total === 0 && !fired.current) {
      fired.current = true;
      onExpire?.();
    }
  }, [p.total, onExpire]);

  if (format === "long") {
    const segments =
      p.days > 0
        ? [`${p.days}d`, `${p.hours}h`, `${p.minutes}m`]
        : [`${p.hours}h`, `${p.minutes}m`, `${p.seconds}s`];
    return (
      <span className={className}>
        {segments.map((segment, index) => (
          <span key={segment} className="countdown-seg">
            {segment}
            {index < segments.length - 1 ? " " : ""}
          </span>
        ))}
      </span>
    );
  }

  const totalMinutes = Math.floor(p.total / 60);
  return (
    <span className={className}>
      {String(totalMinutes).padStart(2, "0")}:{String(p.seconds).padStart(2, "0")}
    </span>
  );
}
