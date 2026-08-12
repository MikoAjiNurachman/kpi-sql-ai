"use client";

import { useEffect, useRef, useState, type KeyboardEvent } from "react";
import { ArrowUp, Loader2 } from "lucide-react";

interface QuestionInputProps {
  disabled: boolean;
  onSubmit: (question: string) => void;
  placeholder?: string;
}

export function QuestionInput({ disabled, onSubmit, placeholder }: QuestionInputProps) {
  const [value, setValue] = useState("");
  const ref = useRef<HTMLTextAreaElement>(null);

  // Tinggi mengikuti isi, sampai batas. Textarea tetap (bukan input) supaya
  // pertanyaan panjang bisa dibaca utuh sebelum dikirim.
  useEffect(() => {
    const el = ref.current;
    if (!el) return;
    el.style.height = "auto";
    el.style.height = Math.min(el.scrollHeight, 200) + "px";
  }, [value]);

  const submit = () => {
    const trimmed = value.trim();
    if (!trimmed || disabled) return;
    onSubmit(trimmed);
    setValue("");
  };

  const onKeyDown = (e: KeyboardEvent<HTMLTextAreaElement>) => {
    if (e.key === "Enter" && !e.shiftKey) {
      e.preventDefault();
      submit();
    }
  };

  return (
    <div className="relative rounded-2xl border border-input bg-card shadow-sm focus-within:border-foreground/25 transition-colors">
      <textarea
        ref={ref}
        value={value}
        onChange={(e) => setValue(e.target.value)}
        onKeyDown={onKeyDown}
        placeholder={placeholder ?? "Tanya apa saja tentang datanya…"}
        rows={1}
        disabled={disabled}
        className="w-full resize-none bg-transparent px-4 py-3.5 pr-14 text-sm leading-relaxed outline-none placeholder:text-muted-foreground/60 disabled:opacity-60"
      />
      <button
        onClick={submit}
        disabled={disabled || !value.trim()}
        aria-label="Kirim"
        className="absolute right-2.5 bottom-2.5 inline-flex h-8 w-8 items-center justify-center rounded-full bg-foreground text-background transition-opacity disabled:opacity-25"
      >
        {disabled ? <Loader2 className="h-4 w-4 animate-spin" /> : <ArrowUp className="h-4 w-4" />}
      </button>
    </div>
  );
}
