import React from "react";
import { createRoot } from "react-dom/client";
import { MotionConfig } from "motion/react";
import { Toaster } from "@/components/motion/animated-toast-stack";
import { TooltipProvider } from "@/components/motion/tooltip";
import { SoundProvider } from "@/lib/sound";
import { App } from "./App.jsx";
import "./beui.css";

createRoot(document.getElementById("root")).render(
  <React.StrictMode>
    <MotionConfig reducedMotion="user">
      <SoundProvider enabled={false}>
        <TooltipProvider>
          <App />
          <Toaster position="bottom-right" />
        </TooltipProvider>
      </SoundProvider>
    </MotionConfig>
  </React.StrictMode>,
);
